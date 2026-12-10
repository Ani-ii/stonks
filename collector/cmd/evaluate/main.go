// Command evaluate scores stored signals against end-of-day prices (M4, v1).
//
//	go run ./cmd/evaluate -db ~/collector.db
//
// It downloads missing price files (NSE bhavcopy, NSE index, BSE bhavcopy), scores every
// signal that has no outcome yet, prints one line per signal and a scorecard.
// It only reads signals/announcements and writes prices, outcomes and alert verdict times: safe next to
// the collector.
//
// With -notify print|telegram it also sends each alerted signal's verdict as a reply to its alert once the
// outcome is final, and with -digest a daily summary (D-089). Telegram needs TELEGRAM_BOT_TOKEN and
// TELEGRAM_CHAT_ID (source ~/.stonks.env).
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"stonks/evaluator"
	"stonks/notify"
	"stonks/prices"
	"stonks/pricesync"
	"stonks/report"
	"stonks/store"
	"stonks/upstox"
)

var ist = time.FixedZone("IST", 5*3600+30*60)

const day = "2006-01-02"

func main() {
	dbPath := flag.String("db", "collector.db", "SQLite file shared with the collector")
	model := flag.String("model", "", "score only signals from this model name (default: all)")
	indexName := flag.String("index", "Nifty 50", "index used to remove market moves")
	target := flag.Float64("target", evaluator.DefaultConfig().TargetPct, "take-profit, % from entry open")
	stop := flag.Float64("stop", evaluator.DefaultConfig().StopPct, "stop-loss, % from entry open")
	cost := flag.Float64("cost", evaluator.DefaultConfig().CostPct, "round-trip cost, %")
	band := flag.Float64("band", 1.0, "excess move below this % counts as NEUTRAL")
	minVol := flag.Float64("min-rel-volume", 0.2, "entry-day volume below this multiple of the 20-day average marks the signal ILLIQUID")
	fetch := flag.Bool("fetch", true, "download missing price files")
	useBSE := flag.Bool("bse", true, "also download BSE bhavcopy (URL unverified)")
	before := flag.Int("days-before", 45, "calendar days of history to load before the first filing")
	useUpstox := flag.Bool("upstox", true, "use Upstox daily bars when UPSTOX_ANALYTICS_TOKEN is set: Nifty 50 days the index file lacks, and bonus/split adjusted stock history (D-108, D-110, D-111)")
	redo := flag.Bool("redo", false, "re-score signals that already have an outcome")
	pause := flag.Duration("pause", 700*time.Millisecond, "pause between downloads")
	nseBase := flag.String("nse-base", prices.NSEBase, "NSE archive base URL (for tests)")
	bseBase := flag.String("bse-base", prices.BSEBase, "BSE base URL (for tests)")
	notifyMode := flag.String("notify", "off", "verdict replies and digest: off, print or telegram")
	digest := flag.Bool("digest", false, "send the daily digest (needs -model; printed when -notify is off)")
	flag.Parse()

	var out *notify.Router
	switch *notifyMode {
	case "off":
	case "print", "telegram":
		rt, err := notify.NewRouter(*notifyMode, os.Getenv, os.Stdout)
		if err != nil {
			log.Fatalf("telegram: %v", err)
		}
		out = rt
	default:
		log.Fatalf("unknown -notify %q; use off, print or telegram", *notifyMode)
	}
	if *digest && *model == "" {
		log.Fatal("-digest needs -model: never mix models in one summary")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	db, err := sql.Open("sqlite", "file:"+*dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	ev := store.NewEval(db)
	if err := ev.EnsureSchema(ctx); err != nil {
		log.Fatalf("schema: %v", err)
	}

	rows, err := ev.ToScore(ctx, *model, *redo)
	if err != nil {
		log.Fatalf("list signals: %v", err)
	}
	if len(rows) == 0 {
		fmt.Println("No signals waiting to be scored.")
	} else {
		first := time.UnixMilli(rows[0].PublishedMs).In(ist)
		last := time.UnixMilli(rows[len(rows)-1].PublishedMs).In(ist)
		today := time.Now().In(ist)
		to := last.AddDate(0, 0, 10)
		if to.After(today) {
			to = today
		}
		if *fetch {
			got, err := pricesync.Fetch(ctx, ev, first.AddDate(0, 0, -*before), to, today, pricesync.Options{
				IndexName: *indexName, UseBSE: *useBSE, NSEBase: *nseBase, BSEBase: *bseBase, Pause: *pause, Out: os.Stdout})
			if err != nil && ctx.Err() == nil {
				log.Fatalf("prices: %v", err)
			}
			fmt.Printf("Price files downloaded this run: NSE %d, index %d, BSE %d\n", got["NSE"], got["IDX"], got["BSE"])
		}
		cfg := evaluator.Config{TargetPct: *target, StopPct: *stop, CostPct: *cost, NeutralBand: *band, VolDays: 20, MinRelVolume: *minVol}
		fmt.Printf("\nScoring %d signals (target %.1f%%, stop %.1f%%, cost %.1f%%, neutral band %.1f%%, index %s)\n\n",
			len(rows), *target, *stop, *cost, *band, *indexName)
		// Nifty 50 for the whole run, read once: Upstox daily candles merged with the NSE index file,
		// which wins on shared days (G2, D-108, D-110).
		var daily pricesync.Daily
		if tok := os.Getenv("UPSTOX_ANALYTICS_TOKEN"); tok != "" && *useUpstox {
			daily = upstox.New(tok)
		}
		idx, err := pricesync.IndexBars(ctx, ev, daily, *indexName, first.AddDate(0, 0, -60).Format(day), to.Format(day))
		if err != nil {
			log.Fatalf("index prices: %v", err)
		}
		if daily != nil {
			fmt.Printf("Index %s: %d days from Upstox, %d from the index file", *indexName, idx.Upstox, idx.Bhav)
			if note := idx.Note(); note != "" {
				fmt.Printf(" (%s)", note)
			}
			fmt.Println()
		}
		// Stock bars: official bhavcopy prices, with the days before a bonus or split adjusted from Upstox (D-111).
		var stocks pricesync.Daily
		if daily != nil {
			stocks = &pricesync.RangeCache{D: daily, From: first.AddDate(0, 0, -61).Format(day), To: last.AddDate(0, 0, 11).Format(day), Pause: 130 * time.Millisecond}
		}
		isins := store.New(db)
		noUpstox := 0
		for _, r := range rows {
			if ctx.Err() != nil {
				break
			}
			pub := time.UnixMilli(r.PublishedMs).In(ist)
			from, till := pub.AddDate(0, 0, -60).Format(day), pub.AddDate(0, 0, 10).Format(day)
			isin, err := isins.ISINFor(ctx, r.ISIN, r.Symbol, r.ScripCode)
			if err != nil {
				log.Fatalf("ISIN: %v", err)
			}
			series, err := pricesync.AdjustedBars(ctx, ev, stocks, isin, r.Source, r.Symbol, r.ScripCode, from, till)
			if err != nil {
				log.Fatalf("prices: %v", err)
			}
			stock, src := series.Bars, series.Src
			if series.UpErr != nil && len(stock) > 0 {
				noUpstox++
			}
			if len(series.Adjusted) > 0 || series.CutAt != "" {
				fmt.Printf("%s: %s\n", r.Company, series.Note())
			}
			index := pricesync.Between(idx.Bars, from, till)
			sig := evaluator.Signal{Symbol: r.Symbol, Direction: strings.ToUpper(r.Direction), PublishedAt: pub,
				DayLoaded: func(date string) bool {
					ok, err := ev.DayOK(ctx, src, date)
					if err != nil {
						log.Printf("price day %s %s: %v", src, date, err)
					}
					return ok // on an error: not loaded, so the signal is retried
				}}
			res := evaluator.Evaluate(sig, stock, index, cfg)
			if err := ev.SaveOutcome(ctx, r.SignalID, src, res, time.Now()); err != nil {
				log.Fatalf("save outcome: %v", err)
			}
			printLine(r, res)
		}
		if stocks != nil && noUpstox > 0 {
			fmt.Printf("%d signals scored without Upstox history (bhavcopy only, cut at a price jump)\n", noUpstox)
		}
	}

	scored, err := ev.ScoredRows(ctx, *model)
	if err != nil {
		log.Fatalf("scorecard: %v", err)
	}
	card := evaluator.BuildCard(scored)
	printScorecard(card)

	if out != nil {
		sendReplies(ctx, out, "verdict", ev.PendingVerdicts, report.FormatVerdict, ev.MarkVerdict, *model)
		sendReplies(ctx, out, "paper-trade result", ev.PendingTradeResults, report.FormatTradeResult, ev.MarkTradeResult, *model)
	}
	if *digest {
		now := time.Now()
		from := now.Add(-24 * time.Hour).UnixMilli()
		sigs, err := ev.DigestSignals(ctx, *model, from)
		if err != nil {
			log.Fatalf("digest: %v", err)
		}
		n, hits, err := ev.ScoredSince(ctx, *model, from)
		if err != nil {
			log.Fatalf("digest: %v", err)
		}
		trades, err := ev.ClosedTrades(ctx, *model)
		if err != nil {
			log.Fatalf("digest: %v", err)
		}
		text := report.FormatDigest(report.Digest{Day: now, Model: *model, Signals: sigs, ScoredN: n, ScoredHits: hits, Card: card, Trades: trades})
		var dst notify.Sender = notify.Printer{W: os.Stdout}
		if out != nil {
			dst = out.Main.S
		}
		if id, err := dst.Send(ctx, text); err != nil {
			log.Printf("ERROR sending digest: %v", err)
		} else {
			log.Printf("digest sent (%d signals, message id %d)", len(sigs), id)
		}
	}
}

// sendReplies threads each pending message (verdict or paper-trade result) under its original message, in
// the chat that message went to (D-098). A failure leaves it pending for the next run; a Telegram rate limit
// stops this kind of message for this run.
func sendReplies(ctx context.Context, rt *notify.Router, kind string,
	list func(context.Context, string) ([]store.VerdictRow, error), format func(store.VerdictRow) string,
	mark func(context.Context, int64, int64, time.Time) error, model string) {
	pending, err := list(ctx, model)
	if err != nil {
		log.Printf("ERROR listing %ss: %v", kind, err)
		return
	}
	sent := 0
	for _, v := range pending {
		if ctx.Err() != nil {
			break
		}
		dst, found := rt.ForChat(v.ChatID)
		replyTo := v.MessageID
		if !found {
			log.Printf("WARN chat of signal %d is no longer configured; sending its %s to the main chat", v.SignalID, kind)
			replyTo = 0
		}
		id, err := dst.Reply(ctx, format(v), replyTo)
		var rl *notify.RateLimitError
		if errors.As(err, &rl) {
			log.Printf("WARN telegram rate limit; %d %ss left for the next run", len(pending)-sent, kind)
			break
		}
		if err != nil {
			log.Printf("ERROR sending %s for signal %d: %v", kind, v.SignalID, err)
			continue
		}
		if err := mark(ctx, v.SignalID, id, time.Now()); err != nil {
			log.Printf("ERROR saving %s for signal %d: %v", kind, v.SignalID, err)
			continue
		}
		sent++
		time.Sleep(time.Second) // stay well under Telegram's per-chat limit
	}
	if len(pending) > 0 {
		fmt.Printf("%ss sent: %d of %d\n", strings.ToUpper(kind[:1])+kind[1:], sent, len(pending))
	}
}

func printLine(r store.ScoreRow, res evaluator.Result) {
	name := []rune(r.Company)
	if len(name) > 26 {
		name = name[:26]
	}
	head := fmt.Sprintf("%s %-26s %-7s %.2f %-6s", r.Source, string(name), strings.ToUpper(r.Direction), r.Confidence, r.Materiality)
	if res.EntryDate == "" {
		why := res.Status
		if res.Bucket != "" {
			why += " (" + res.Bucket + ")"
		}
		fmt.Printf("%s | %s\n", head, why)
		return
	}
	tag := ""
	if res.Status != evaluator.StatusOK {
		tag = " [" + res.Status + ", not scored]"
	}
	mark := "x"
	if res.Hit {
		mark = "ok"
	}
	fmt.Printf("%s | %s %s | gap %+.2f%% open-close %+.2f%% excess %+.2f%% | vol x%.1f | actual %s %s | %s %+.2f%%%s\n",
		head, res.Bucket, res.EntryDate, res.GapPct, res.OpenToClosePct, res.ExcessTotalPct, res.RelVolume,
		res.Label, mark, res.ExitReason, res.TradePct, tag)
}

func counts(m map[string]int) string {
	if len(m) == 0 {
		return "none"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
	}
	return strings.Join(parts, ", ")
}

func rate(hits, n int) string { return fmt.Sprintf("%3.0f%%", 100*float64(hits)/float64(n)) }

// printScorecard shows how the headline population was formed (D-083), then every group with the
// model and all baselines computed on the same rows (D-082).
func printScorecard(c evaluator.Card) {
	fmt.Println("\n=== Scorecard (after-close and pre-open filings, scored on daily bars) ===")
	if c.Total == 0 {
		fmt.Println("  nothing scored yet")
		return
	}
	fmt.Printf("Outcomes: %d. Same company + same entry day collapsed: %d removed (%d groups disagreed on direction).\n",
		c.Total, c.Duplicates, c.DupDisagree)
	fmt.Printf("Status after dedupe: %s  (only OK is scored)\n", counts(c.Status))
	fmt.Printf("Excluded from headline (OK but figures rejected): %s\n", counts(c.Excluded))
	fmt.Printf("Flags kept in headline: %s\n", counts(c.SoftFlags))
	for i, g := range c.Groups {
		if g.N == 0 {
			fmt.Printf("\n[%s] n=0\n", g.Name)
			continue
		}
		head := ""
		if i == 0 {
			head = " (HEADLINE)"
		}
		profit := "n/a (no profit figures)"
		if g.ProfitN > 0 {
			profit = fmt.Sprintf("%s (figures on %d rows)", rate(g.ProfitHits, g.N), g.ProfitN)
		}
		fmt.Printf("\n[%s]%s n=%d  model %s | always UP %s, DOWN %s, NEUTRAL %s | profit-up %s\n",
			g.Name, head, g.N, rate(g.Hits, g.N), rate(g.Labels["UP"], g.N), rate(g.Labels["DOWN"], g.N),
			rate(g.Labels["NEUTRAL"], g.N), profit)
		for _, d := range g.ByDir {
			win, avg := "n/a", "n/a"
			if d.Trades > 0 {
				win = fmt.Sprintf("%.0f%%", 100*float64(d.Wins)/float64(d.Trades))
				avg = fmt.Sprintf("%+.2f%%", d.AvgTradePct())
			}
			fmt.Printf("  signal %-7s n=%-3d hit %s | trades %d win rate %s avg after costs %s\n",
				d.Direction, d.N, rate(d.Hits, d.N), d.Trades, win, avg)
		}
	}
	fmt.Println("\nAll rates in a group use the same rows. profit-up: UP if net profit > year ago, DOWN if lower, else NEUTRAL.")
	if c.Groups[0].N < 100 {
		fmt.Println("Note: fewer than 100 scored signals; treat these numbers as anecdotes, not evidence.")
	}
}
