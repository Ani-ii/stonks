// Command runner turns new filings into stored signals (and, if you ask for it, Telegram alerts).
// Run it next to the collector; both use the same SQLite file.
//
//	go run ./cmd/runner -db ~/collector.db -provider mock -notify print        # no model, no Telegram
//	go run ./cmd/runner -db ~/collector.db -provider gemini -notify print      # real model, alerts printed
//	go run ./cmd/runner -db ~/collector.db -provider gemini -notify telegram   # real model, real alerts
//
// Secrets come from environment variables only: GEMINI_API_KEY, TELEGRAM_BOT_TOKEN, TELEGRAM_CHAT_ID
// (optional per-chat routing: see notify.Router, D-098), UPSTOX_ANALYTICS_TOKEN (optional, read-only: live
// "today so far" line, chart under each alert, live paper trades, D-101)
// (put them in ~/.stonks.env and run `source ~/.stonks.env` first).
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"stonks/analyzer"
	"stonks/announce"
	"stonks/attach"
	"stonks/chart"
	"stonks/dataset"
	"stonks/evaluator"
	"stonks/livetrade"
	"stonks/notify"
	"stonks/prices"
	"stonks/pricesync"
	"stonks/runner"
	"stonks/store"
	"stonks/upstox"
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
	useCharts := flag.Bool("charts", true, "post a price chart under each alert (needs UPSTOX_ANALYTICS_TOKEN)")
	liveTrades := flag.Bool("live-trades", true, "paper trades on Upstox prices: live in market hours, next-open otherwise (needs UPSTOX_ANALYTICS_TOKEN and a trades chat)")
	useDataset := flag.Bool("dataset", true, "store training features for every signal and label them from Upstox candles after their session (D-105)")
	tryChart := flag.String("try-chart", "", "draw the chart for this ISIN to /tmp/stonks-chart.png and exit (test)")
	flag.Parse()

	var up *upstox.Client
	if tok := os.Getenv("UPSTOX_ANALYTICS_TOKEN"); tok != "" {
		up = upstox.New(tok)
	}
	if *tryChart != "" {
		if up == nil {
			die("UPSTOX_ANALYTICS_TOKEN is not set. Run: source ~/.stonks.env")
		}
		png, err := drawChart(context.Background(), up, *tryChart, announce.Announcement{Company: *tryChart, DisseminatedAt: time.Now()})
		if err != nil {
			die("%v", err)
		}
		if err := os.WriteFile("/tmp/stonks-chart.png", png, 0o644); err != nil {
			die("%v", err)
		}
		fmt.Println("wrote /tmp/stonks-chart.png")
		return
	}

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
	case "print", "telegram":
		rt, err := notify.NewRouter(*notifyMode, os.Getenv, os.Stdout)
		if err != nil {
			die("%v", err)
		}
		notifier = rt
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
	if rt, ok := notifier.(*notify.Router); ok {
		rt.Warn = func(f string, a ...any) { logger.Printf("WARN "+f, a...) }
	}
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
	snap := &dataset.Snapshotter{Save: st.SaveFeatures, Now: time.Now}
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
		// Daily bars from Upstox and the bhavcopy, which wins on shared days (G2, D-108, D-110).
		var daily pricesync.Daily
		var isins *store.SQLite
		if up != nil {
			daily, isins = up, store.New(pdb)
		}
		bars := func(ctx context.Context, a announce.Announcement) ([]evaluator.Bar, error) {
			return filingBars(ctx, ev, daily, isins, a, logger)
		}
		r.PreMove = func(ctx context.Context, a announce.Announcement) string { return preMoveLine(ctx, bars, a) }
		snap.Bars = bars
	}
	if up != nil {
		// ISIN lookups and live trades use their own connection (the runner's handle has one connection).
		ldb, err := sql.Open("sqlite", "file:"+*dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
		if err != nil {
			die("%v", err)
		}
		defer ldb.Close()
		lst := store.New(ldb)
		// Upstox instrument list for ISIN lookups (G2, D-107): refreshed when older than 20 h, checked every 6 h.
		go func() {
			hc := &http.Client{Timeout: 2 * time.Minute}
			for {
				refreshInstruments(ctx, hc, lst, logger)
				select {
				case <-ctx.Done():
					return
				case <-time.After(6 * time.Hour):
				}
			}
		}()
		isinOf := func(ctx context.Context, a announce.Announcement) string {
			isin, err := lst.ISINFor(ctx, a.ISIN, a.Symbol, a.ScripCode)
			if err != nil {
				logger.Printf("WARN ISIN lookup: %v", err)
			}
			return isin
		}
		if base := r.PreMove; base != nil {
			r.PreMove = func(ctx context.Context, a announce.Announcement) string {
				return withToday(ctx, base(ctx, a), up, isinOf(ctx, a), time.Now())
			}
		}
		if *useCharts && notifier != nil {
			r.Chart = func(ctx context.Context, a announce.Announcement) ([]byte, error) {
				isin := isinOf(ctx, a)
				if isin == "" {
					return nil, fmt.Errorf("no ISIN")
				}
				return drawChart(ctx, up, isin, a)
			}
		}
		if rt, ok := notifier.(*notify.Router); ok && *liveTrades && rt.Trades != nil {
			tr := &livetrade.Trader{S: lst, M: up, N: rt, Cfg: evaluator.DefaultConfig(), Now: time.Now, Log: logger}
			r.LiveTrade = tr.Open
			r.NextOpenTrade = tr.OpenNext
			go func() {
				for {
					tr.SettleDue(ctx)
					select {
					case <-ctx.Done():
						return
					case <-time.After(5 * time.Minute):
					}
				}
			}()
		}
		if *useDataset {
			snap.Quote = func(ctx context.Context, a announce.Announcement) (upstox.Quote, error) {
				isin := isinOf(ctx, a)
				if isin == "" {
					return upstox.Quote{}, fmt.Errorf("no ISIN")
				}
				return up.QuoteISIN(ctx, isin)
			}
			lab := &dataset.Labeller{S: lst, M: up, Cfg: evaluator.DefaultConfig(), Now: time.Now, Log: logger}
			go func() {
				for {
					if n := lab.Run(ctx, 200); n > 0 {
						logger.Printf("dataset: labelled %d signals", n)
					}
					select {
					case <-ctx.Done():
						return
					case <-time.After(30 * time.Minute):
					}
				}
			}()
		}
		logger.Printf("upstox: live line on, charts=%v, live trades=%v, dataset labels=%v", r.Chart != nil, r.LiveTrade != nil, *useDataset)
	}
	if *useDataset {
		r.Snapshot = func(ctx context.Context, id int64, row store.Row, sig analyzer.Signal, textChars int, created time.Time, gate bool) {
			in := dataset.Input{Row: row, Sig: sig, TextChars: textChars, Created: created, Gate: gate}
			if err := snap.Take(ctx, id, in, false); err != nil {
				logger.Printf("ERROR dataset snapshot for signal %d: %v", id, err)
			}
		}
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

// filingBars returns the daily bars of the filing's stock from 60 days before it to its day: Upstox daily
// candles by ISIN merged with the bhavcopy (pricesync.Merge), or the bhavcopy alone without Upstox (D-108).
func filingBars(ctx context.Context, ev *store.Eval, up pricesync.Daily, isins *store.SQLite, a announce.Announcement, logger *log.Logger) ([]evaluator.Bar, error) {
	pub := a.DisseminatedAt
	if pub.IsZero() {
		pub = time.Now()
	}
	from, to := pub.AddDate(0, 0, -60).Format("2006-01-02"), pub.In(announce.IST).Format("2006-01-02")
	isin := a.ISIN
	if isins != nil {
		if got, err := isins.ISINFor(ctx, a.ISIN, a.Symbol, a.ScripCode); err == nil && got != "" {
			isin = got
		}
	}
	s, err := pricesync.StockBars(ctx, ev, up, isin, a.Source, a.Symbol, a.ScripCode, from, to)
	if err != nil {
		return nil, err
	}
	if note := s.Note(); note != "" && up != nil {
		logger.Printf("daily bars %s (%s, %d upstox + %d bhavcopy): %s", a.Company, s.Src, s.Upstox, s.Bhav, note)
	}
	return s.Bars, nil
}

// preMoveLine describes how the stock moved before the filing, from daily closes (D-084).
func preMoveLine(ctx context.Context, barsOf func(context.Context, announce.Announcement) ([]evaluator.Bar, error), a announce.Announcement) string {
	pub := a.DisseminatedAt
	if pub.IsZero() {
		pub = time.Now()
	}
	bars, err := barsOf(ctx, a)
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

// withToday adds the live move of the current session to the pre-move text (D-101): the daily closes stop at
// the last published bhavcopy, so an alert in market hours (or before ~16:50 IST) missed today's move.
func withToday(ctx context.Context, pre string, up *upstox.Client, isin string, now time.Time) string {
	if isin == "" || pre == "" {
		return pre
	}
	q, err := up.QuoteISIN(ctx, isin)
	if err != nil || q.TradeTime.IsZero() || q.PrevClose <= 0 {
		return pre
	}
	tt, n := q.TradeTime.In(announce.IST), now.In(announce.IST)
	if tt.Format("2006-01-02") != n.Format("2006-01-02") {
		return pre // no trade today (weekend, holiday, before the open): the daily closes are complete
	}
	if strings.Contains(pre, "prices to "+n.Format("02 Jan")+" close") {
		return pre // today's bhavcopy is already in the 1-day move
	}
	label := "Today"
	if evaluator.InMarketHours(now) {
		label = "Today so far"
	}
	return fmt.Sprintf("%s\n• %s %+.1f%% (%s at %s; prev close %s)", pre, label, q.ChangePct(),
		chart.Price(q.Last), tt.Format("15:04"), chart.Price(q.PrevClose))
}

// drawChart builds the PNG posted under an alert: about one month of daily closes before today, and today's
// 5-minute line if the stock traded today (D-101).
func drawChart(ctx context.Context, up *upstox.Client, isin string, a announce.Announcement) ([]byte, error) {
	q, err := up.QuoteISIN(ctx, isin)
	if err != nil {
		return nil, err
	}
	now := time.Now().In(announce.IST)
	today := now.Format("2006-01-02")
	daily, err := up.Daily(ctx, q.Key, now.AddDate(0, 0, -45).Format("2006-01-02"), now.AddDate(0, 0, -1).Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	d := chart.Data{PrevClose: q.PrevClose, Filed: a.DisseminatedAt}
	for _, c := range daily {
		if c.T.In(announce.IST).Format("2006-01-02") != today {
			d.Daily = append(d.Daily, chart.Point{T: c.T, Close: c.Close})
		}
	}
	tradedToday := !q.TradeTime.IsZero() && q.TradeTime.In(announce.IST).Format("2006-01-02") == today
	// Upstox publishes a session's daily candle some hours after it ends (on 9 Dec 01:00 IST the 8 Dec bar
	// was missing), so add the last finished session from the quote when the history stops before it.
	lastDay := ""
	if len(d.Daily) > 0 {
		lastDay = d.Daily[len(d.Daily)-1].T.In(announce.IST).Format("2006-01-02")
	}
	if !tradedToday && !q.TradeTime.IsZero() {
		if day := q.TradeTime.In(announce.IST); day.Format("2006-01-02") > lastDay {
			d.Daily = append(d.Daily, chart.Point{T: day, Close: q.Last})
		}
	} else if tradedToday {
		prev := now.AddDate(0, 0, -1)
		for prev.Weekday() == time.Saturday || prev.Weekday() == time.Sunday {
			prev = prev.AddDate(0, 0, -1)
		}
		if prev.Format("2006-01-02") > lastDay && q.PrevClose > 0 {
			d.Daily = append(d.Daily, chart.Point{T: prev, Close: q.PrevClose}) // date assumes no holiday
		}
	}
	if len(d.Daily) > 22 {
		d.Daily = d.Daily[len(d.Daily)-22:]
	}
	if tradedToday {
		if cs, err := up.Intraday(ctx, q.Key, 5); err == nil {
			for _, c := range cs {
				d.Intraday = append(d.Intraday, chart.Point{T: c.T, Close: c.Close})
			}
		}
	}
	exch := strings.SplitN(q.Key, "_", 2)[0]
	d.Title = fmt.Sprintf("%s · %s (%s)", a.Company, q.Symbol, exch)
	if tradedToday {
		d.Subtitle = fmt.Sprintf("%s · %+.1f%% today · prev close %s · at %s IST", chart.Price(q.Last), q.ChangePct(),
			chart.Price(q.PrevClose), q.TradeTime.In(announce.IST).Format("15:04"))
	} else {
		d.PrevClose = 0
		d.Subtitle = fmt.Sprintf("Last close %s · market closed today", chart.Price(q.Last))
	}
	return chart.Render(d)
}

// refreshInstruments downloads the Upstox instrument list when the stored one is older than 20 hours.
func refreshInstruments(ctx context.Context, hc *http.Client, st *store.SQLite, logger *log.Logger) {
	if age, err := st.InstrumentsAge(ctx, "BSE"); err == nil && time.Since(age) < 20*time.Hour {
		if nse, err := st.InstrumentsAge(ctx, "NSE"); err == nil && time.Since(nse) < 20*time.Hour {
			return
		}
	}
	got, err := upstox.RefreshInstruments(ctx, hc, func(ex string, list []upstox.Instrument) error {
		return st.SaveInstruments(ctx, ex, list, time.Now())
	})
	if err != nil {
		logger.Printf("WARN instrument list: %v (ISIN lookups use the stored list and the bhavcopy)", err)
	}
	if len(got) > 0 {
		logger.Printf("instrument list refreshed: NSE %d, BSE %d", got["NSE"], got["BSE"])
	}
}
