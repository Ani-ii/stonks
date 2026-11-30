// Command status prints a health report of the pipeline from the database alone (D-087):
//
//	go run ./cmd/status -db ~/spike/collector.db
//
// It opens the database read-only, so it is safe at any time. Exit code 1 when the collector is stale
// (no new row for -stale during weekday busy hours), so it can drive an alert later.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"stonks/health"
)

func main() {
	dbPath := flag.String("db", "collector.db", "SQLite file written by the collector")
	lookback := flag.Duration("lookback", 14*24*time.Hour, "how far back to look for collector gaps")
	minGap := flag.Duration("min-gap", 30*time.Minute, "a silence this long inside weekday 09:00-21:00 IST counts as a gap")
	stale := flag.Duration("stale", 15*time.Minute, "busy-hours silence after which the collector counts as stale (exit code 1)")
	flag.Parse()

	if _, err := os.Stat(*dbPath); err != nil {
		fmt.Fprintf(os.Stderr, "database: %v\n", err)
		os.Exit(2)
	}
	db, err := sql.Open("sqlite", "file:"+*dbPath+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	defer db.Close()

	now := time.Now()
	r, err := health.Build(context.Background(), db, now, *lookback, *minGap)
	if err != nil {
		fmt.Fprintf(os.Stderr, "report: %v\n", err)
		os.Exit(2)
	}
	ist := func(t time.Time) string { return t.In(health.IST).Format("Mon 02 Jan 15:04") }

	fmt.Printf("=== stonks status, %s IST ===\n", ist(now))
	isStale := r.Stale(*stale)
	state := "OK"
	if isStale {
		state = "STALE (no new rows during busy hours; is stonks-collector running?)"
	}
	fmt.Printf("\nCollector: %s\n", state)
	for _, src := range []string{"NSE", "BSE"} {
		if t, ok := r.LastSeen[src]; ok {
			fmt.Printf("  %s last row %s IST (%s ago), %d rows in 24h\n", src, ist(t), health.Ago(now.Sub(t)), r.Rows24h[src])
		} else {
			fmt.Printf("  %s no rows yet\n", src)
		}
	}
	fmt.Printf("  Gaps (>= %s of weekday 09:00-21:00 IST silence) in the last %d days: %d\n", health.Ago(*minGap), int(lookback.Hours()/24), len(r.Gaps))
	for _, g := range r.Gaps {
		fmt.Printf("    %s -> %s IST, %s of busy hours missed\n", ist(g.From), ist(g.To), health.Ago(g.Busy))
	}

	fmt.Println("\nRunner:")
	if !r.HasRunner {
		fmt.Println("  not run on this database yet (no triage/signals tables)")
	} else {
		fmt.Printf("  triage in 24h: %s\n", counts(r.Triage24h))
		fmt.Printf("  ANALYZE filings waiting for a signal: %d\n", r.PendingAnalyze)
		fmt.Printf("  signals in 24h: %s; alerts sent in 24h: %d\n", counts(r.Signals24h), r.Alerts24h)
		if r.LastSignal.IsZero() {
			fmt.Println("  no signals yet")
		} else {
			fmt.Printf("  last signal %s IST (%s ago)\n", ist(r.LastSignal), health.Ago(now.Sub(r.LastSignal)))
		}
	}

	fmt.Println("\nEvaluator:")
	if !r.HasEval {
		fmt.Println("  not run on this database yet (no outcomes table)")
	} else {
		fmt.Printf("  outcomes: %s; signals not scored yet: %d\n", counts(r.Outcomes), r.Unscored)
		var p []string
		for _, src := range []string{"NSE", "IDX", "BSE"} {
			if d := r.LastPrice[src]; d != "" {
				p = append(p, src+" "+d)
			}
		}
		if len(p) == 0 {
			fmt.Println("  no price files yet")
		} else {
			fmt.Printf("  newest price files: %s\n", strings.Join(p, ", "))
		}
	}
	if isStale {
		os.Exit(1)
	}
}

func counts(m map[string]int) string {
	if len(m) == 0 {
		return "none"
	}
	var parts []string
	for _, k := range health.Sorted(m) {
		name := k
		if name == "" {
			name = "(blank)"
		}
		parts = append(parts, fmt.Sprintf("%s %d", name, m[k]))
	}
	return strings.Join(parts, ", ")
}
