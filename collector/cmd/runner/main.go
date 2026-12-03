// Command runner turns new filings into stored signals (and, if you ask for it, Telegram alerts).
// Run it next to the collector; both use the same SQLite file.
//
//	go run ./cmd/runner -db ~/collector.db -provider mock -notify print        # no model, no Telegram
//	go run ./cmd/runner -db ~/collector.db -provider gemini -notify print      # real model, alerts printed
//	go run ./cmd/runner -db ~/collector.db -provider gemini -notify telegram   # real model, real alerts
//
// Secrets come from environment variables only: GEMINI_API_KEY, TELEGRAM_BOT_TOKEN, TELEGRAM_CHAT_ID
// (put them in ~/.stonks.env and run `source ~/.stonks.env` first).
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"stonks/analyzer"
	"stonks/announce"
	"stonks/attach"
	"stonks/evaluator"
	"stonks/notify"
	"stonks/prices"
	"stonks/pricesync"
	"stonks/runner"
	"stonks/store"
)

func die(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(2)
}

func main() {
	dbPath := flag.String("db", "collector.db", "SQLite file written by the collector")
	provider := flag.String("provider", "mock", "mock or gemini")
	model := flag.String("model", "gemini-3.5-flash-lite", "Gemini model id (pin an exact id, not a -latest alias)")
	usePDF := flag.Bool("pdf", true, "download each filing's PDF and give its text to the model (needs pdftotext)")
	notifyMode := flag.String("notify", "off", "off, print or telegram")
	interval := flag.Duration("interval", 10*time.Second, "pause between passes")
	since := flag.Duration("since", 6*time.Hour, "only consider filings published within this window")
	dailyCap := flag.Int("daily-cap", 450, "maximum model calls per rolling 24 hours (free tier: 500); 0 = no cap")
	minMat := flag.String("min-materiality", "medium", "alerts need at least this materiality: high or medium")
	minConf := flag.Float64("min-confidence", 0.5, "alerts need at least this confidence")
	preMove := flag.Bool("premove", true, "add an 'already moved?' line (1/5/20-day move, 20-day range) to alerts; keeps daily price files synced")
	priceEvery := flag.Duration("price-sync", 30*time.Minute, "how often to download new daily price files (with -premove)")
	flag.Parse()

	var an analyzer.Analyzer
	switch *provider {
	case "mock":
		an = analyzer.Mock{}
	case "gemini":
		key := os.Getenv("GEMINI_API_KEY")
		if key == "" {
			die("GEMINI_API_KEY is not set. Run: source ~/.stonks.env")
		}
		an = analyzer.NewGemini(key, *model)
	default:
		die("unknown -provider %q; use mock or gemini", *provider)
	}

	var notifier runner.Notifier
	switch *notifyMode {
	case "off":
	case "print":
		notifier = notify.Printer{W: os.Stdout}
	case "telegram":
		tg := notify.NewTelegram(os.Getenv("TELEGRAM_BOT_TOKEN"), os.Getenv("TELEGRAM_CHAT_ID"))
		if err := tg.Check(); err != nil {
			die("%v", err)
		}
		notifier = tg
	default:
		die("unknown -notify %q; use off, print or telegram", *notifyMode)
	}

	db, err := sql.Open("sqlite", "file:"+*dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		die("%v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	st := store.New(db)
	if err := st.Migrate(ctx); err != nil {
		die("migrate: %v", err)
	}

	logger := log.New(os.Stdout, "", log.LstdFlags)
	r := runner.New(st, an, runner.Config{
		Since: *since, DailyCap: *dailyCap, MinMateriality: *minMat, MinConfidence: *minConf,
	}, logger)
	r.N = notifier
	if *usePDF {
		cache, err := os.UserCacheDir()
		if err != nil {
			cache = os.TempDir()
		}
		att := attach.New(cache + "/stonks-attach")
		r.Text, r.Link = att.Text, att.URL
	}
	if *preMove {
		// Own connection, like cmd/evaluate: the runner's handle is limited to one connection.
		pdb, err := sql.Open("sqlite", "file:"+*dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
		if err != nil {
			die("%v", err)
		}
		defer pdb.Close()
		ev := store.NewEval(pdb)
		if err := ev.EnsureSchema(ctx); err != nil {
			die("price tables: %v", err)
		}
		// First sync before any analysis, so the first alerts after a start already have full price
		// history (on 1 Dec the first two alerts showed only 1-day/5-day moves while the sync ran).
		logger.Printf("price sync: first download before analysing (about 1-2 minutes on a fresh database)")
		syncOnce(ctx, ev, logger)
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-time.After(*priceEvery):
				}
				syncOnce(ctx, ev, logger)
			}
		}()
		r.PreMove = func(ctx context.Context, a announce.Announcement) string { return preMoveLine(ctx, ev, a) }
	}
	logger.Printf("runner started: db=%s model=%s pdf=%v notify=%s since=%v daily-cap=%d (Ctrl+C to stop)",
		*dbPath, an.Name(), *usePDF, *notifyMode, *since, *dailyCap)
	r.Run(ctx, *interval)
	logger.Println("runner stopped")
}

// syncOnce downloads missing daily price files for the last 45 calendar days (D-072), so the pre-move line
// uses fresh closes. Today's files appear in the evening (U-21); until then they answer 404 and are tried
// again on the next sync.
func syncOnce(ctx context.Context, ev *store.Eval, logger *log.Logger) {
	opts := pricesync.Options{IndexName: "Nifty 50", UseBSE: true, NSEBase: prices.NSEBase, BSEBase: prices.BSEBase,
		Pause: 700 * time.Millisecond, Out: logger.Writer()}
	now := time.Now()
	got, err := pricesync.Fetch(ctx, ev, now.AddDate(0, 0, -45), now, now, opts)
	switch {
	case ctx.Err() != nil:
	case err != nil:
		logger.Printf("WARN price sync: %v", err)
	case len(got) > 0:
		logger.Printf("price sync: downloaded NSE %d, index %d, BSE %d files", got["NSE"], got["IDX"], got["BSE"])
	}
}

// preMoveLine describes how the stock moved before the filing, from the stored daily closes (D-084).
func preMoveLine(ctx context.Context, ev *store.Eval, a announce.Announcement) string {
	pub := a.DisseminatedAt
	if pub.IsZero() {
		pub = time.Now()
	}
	from, to := pub.AddDate(0, 0, -60).Format("2006-01-02"), pub.In(announce.IST).Format("2006-01-02")
	bars, _, err := pricesync.FindBars(ctx, ev, a.Source, a.Symbol, a.ScripCode, a.ISIN, from, to)
	if err != nil {
		return ""
	}
	f, asOf := evaluator.PreMoveAt(bars, pub)
	lines := f.Plain()
	if asOf == "" || len(lines) == 0 {
		return "Before this news: no price history yet"
	}
	day := asOf
	if t, err := time.Parse("2006-01-02", asOf); err == nil {
		day = t.Format("02 Jan")
	}
	return fmt.Sprintf("Before this news (prices to %s close):\n• %s", day, strings.Join(lines, "\n• "))
}
