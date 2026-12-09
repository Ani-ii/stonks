// Command dataset manages the training data (D-105): one row per signal with the features known at signal
// time and a label from Upstox 5-minute candles. The runner fills both for new signals; this command
// backfills old signals, labels on demand and exports a CSV for training in Python.
//
//	go run ./cmd/dataset -db ~/spike/collector.db                     # counts by label status
//	go run ./cmd/dataset -db ~/spike/collector.db -backfill           # snapshot signals that have no row
//	go run ./cmd/dataset -db ~/spike/collector.db -instruments        # refresh the Upstox instrument list (ISINs)
//	go run ./cmd/dataset -db ~/spike/collector.db -label 500          # label up to 500 rows (UPSTOX_ANALYTICS_TOKEN)
//	go run ./cmd/dataset -db ~/spike/collector.db -csv ~/dataset.csv  # export
package main

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"time"

	_ "modernc.org/sqlite"

	"stonks/announce"
	"stonks/dataset"
	"stonks/evaluator"
	"stonks/pricesync"
	"stonks/store"
	"stonks/upstox"
)

func die(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(2)
}

func main() {
	dbPath := flag.String("db", "collector.db", "SQLite file shared with the collector and runner")
	backfill := flag.Bool("backfill", false, "store features for signals that have none (pre-move from stored daily closes; no live quote)")
	instruments := flag.Bool("instruments", false, "refresh the Upstox instrument list (ISIN lookups, D-107) before the other steps")
	retry := flag.Bool("retry-no-upstox", false, "put rows labelled no_upstox back to pending (after -instruments found more ISINs)")
	label := flag.Int("label", 0, "label up to this many pending rows from Upstox candles (needs UPSTOX_ANALYTICS_TOKEN)")
	csvPath := flag.String("csv", "", "write all rows (features + labels) to this CSV file")
	flag.Parse()

	db, err := sql.Open("sqlite", "file:"+*dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		die("%v", err)
	}
	defer db.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	st := store.New(db)
	if err := st.Migrate(ctx); err != nil {
		die("migrate: %v", err)
	}
	ev := store.NewEval(db)
	if err := ev.EnsureSchema(ctx); err != nil {
		die("price tables: %v", err)
	}
	logger := log.New(os.Stdout, "", log.LstdFlags)

	if *instruments {
		got, err := upstox.RefreshInstruments(ctx, &http.Client{Timeout: 2 * time.Minute}, func(ex string, list []upstox.Instrument) error {
			return st.SaveInstruments(ctx, ex, list, time.Now())
		})
		if err != nil {
			die("instruments: %v", err)
		}
		logger.Printf("instrument list refreshed: NSE %d, BSE %d", got["NSE"], got["BSE"])
	}

	if *retry {
		n, err := st.RetryLabels(ctx, store.LabelNoUpstox)
		if err != nil {
			die("retry: %v", err)
		}
		logger.Printf("retry: %d no_upstox rows back to pending", n)
	}

	if *backfill {
		snap := &dataset.Snapshotter{Save: st.SaveFeatures, Now: time.Now,
			Bars: func(ctx context.Context, a announce.Announcement) ([]evaluator.Bar, error) {
				from := a.DisseminatedAt.AddDate(0, 0, -60).Format("2006-01-02")
				to := a.DisseminatedAt.In(announce.IST).Format("2006-01-02")
				bars, _, err := pricesync.FindBars(ctx, ev, a.Source, a.Symbol, a.ScripCode, a.ISIN, from, to)
				return bars, err
			}}
		total := 0
		for ctx.Err() == nil {
			list, err := st.Unsnapshotted(ctx, 500)
			if err != nil {
				die("backfill: %v", err)
			}
			if len(list) == 0 {
				break
			}
			n, err := snap.Backfill(ctx, list)
			total += n
			if err != nil {
				die("backfill: %v (after %d)", err, total)
			}
		}
		logger.Printf("backfill: stored features for %d signals", total)
	}

	if *label > 0 {
		tok := os.Getenv("UPSTOX_ANALYTICS_TOKEN")
		if tok == "" {
			die("UPSTOX_ANALYTICS_TOKEN is not set. Run: source ~/.stonks.env")
		}
		lab := &dataset.Labeller{S: st, M: upstox.New(tok), Cfg: evaluator.DefaultConfig(), Now: time.Now, Log: logger}
		logger.Printf("label: %d rows got a final label", lab.Run(ctx, *label))
	}

	if *csvPath != "" {
		n, err := export(ctx, st, *csvPath)
		if err != nil {
			die("csv: %v", err)
		}
		logger.Printf("csv: wrote %d rows to %s", n, *csvPath)
	}

	counts, err := st.MLCounts(ctx)
	if err != nil {
		die("%v", err)
	}
	keys := make([]string, 0, len(counts))
	total := 0
	for k, n := range counts {
		keys = append(keys, k)
		total += n
	}
	sort.Strings(keys)
	fmt.Printf("dataset rows: %d\n", total)
	for _, k := range keys {
		fmt.Printf("  %-11s %d\n", k, counts[k])
	}
}

// export writes one CSV line per row: ids and time, the features in Columns order, then the label.
func export(ctx context.Context, st *store.SQLite, path string) (int, error) {
	rows, err := st.MLExport(ctx)
	if err != nil {
		return 0, err
	}
	f, err := os.Create(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	cols := dataset.Columns()
	head := append([]string{"signal_id", "created_ist"}, cols...)
	head = append(head, "label_status", "session_day", "entry_price", "long_exit", "long_pct", "short_exit", "short_pct", "close_pct", "nifty_pct", "excess_pct")
	if err := w.Write(head); err != nil {
		return 0, err
	}
	for _, r := range rows {
		var m map[string]any
		if err := json.Unmarshal([]byte(r.FeaturesJSON), &m); err != nil {
			return 0, fmt.Errorf("signal %d: %w", r.SignalID, err)
		}
		line := []string{strconv.FormatInt(r.SignalID, 10), time.UnixMilli(r.CreatedMs).In(announce.IST).Format("2006-01-02 15:04:05")}
		for _, c := range cols {
			line = append(line, cell(m[c]))
		}
		excess := ""
		if r.ClosePct.Valid && r.NiftyPct.Valid {
			excess = strconv.FormatFloat(r.ClosePct.Float64-r.NiftyPct.Float64, 'f', 4, 64)
		}
		line = append(line, r.Status, r.SessionDay, num(r.Entry), r.LongExit, num(r.LongPct), r.ShortExit, num(r.ShortPct),
			num(r.ClosePct), num(r.NiftyPct), excess)
		if err := w.Write(line); err != nil {
			return 0, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return 0, err
	}
	return len(rows), f.Close()
}

// cell prints a JSON value; null and missing are empty (pandas reads them as NaN).
func cell(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		if x {
			return "1"
		}
		return "0"
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

func num(v sql.NullFloat64) string {
	if !v.Valid {
		return ""
	}
	return strconv.FormatFloat(v.Float64, 'f', 4, 64)
}
