// Command status prints a health report of the pipeline from the database alone (D-087):
//
//	go run ./cmd/status -db ~/spike/collector.db
//
// It opens the database read-only, so it is safe at any time. Exit code 1 when the collector is stale
// (no new row for -stale during weekday busy hours) or one exchange is (no new row from it for
// -source-stale, D-094).
//
// With -alert print|telegram it prints nothing else and sends one message per STALE episode (collector
// or single exchange) and per collector gap, remembering what it sent in -state (D-092). Run by stonks-status.timer every 10 minutes;
// Telegram needs TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID (source ~/.stonks.env).
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"reflect"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"stonks/health"
	"stonks/notify"
)

func main() {
	dbPath := flag.String("db", "collector.db", "SQLite file written by the collector")
	lookback := flag.Duration("lookback", 14*24*time.Hour, "how far back to look for collector gaps")
	minGap := flag.Duration("min-gap", 30*time.Minute, "a silence this long inside weekday 09:00-21:00 IST counts as a gap")
	stale := flag.Duration("stale", 15*time.Minute, "busy-hours silence after which the collector counts as stale (exit code 1)")
	sourceStale := flag.Duration("source-stale", time.Hour, "busy-hours silence of ONE exchange after which it counts as stale (D-094)")
	alertMode := flag.String("alert", "off", "off (print the report), print or telegram (send STALE/gap alerts only)")
	statePath := flag.String("state", os.ExpandEnv("$HOME/spike/status-alert.json"), "with -alert: file that remembers what was already sent")
	recent := flag.Duration("recent", 6*time.Hour, "with -alert: report a closed gap only if it ended this recently")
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
	if *alertMode != "off" {
		if err := sendAlerts(r, *alertMode, *statePath, *stale, *sourceStale, *recent); err != nil {
			fmt.Fprintf(os.Stderr, "alert: %v\n", err)
			os.Exit(2)
		}
		return
	}
	ist := func(t time.Time) string { return t.In(health.IST).Format("Mon 02 Jan 15:04") }

	fmt.Printf("=== stonks status, %s IST ===\n", ist(now))
	isStale := r.Stale(*stale)
	var staleSrc []string
	for _, src := range health.Sources {
		if r.SourceStale(src, *sourceStale) {
			staleSrc = append(staleSrc, src)
		}
	}
	state := "OK"
	switch {
	case isStale:
		state = "STALE (no new rows during busy hours; is stonks-collector running?)"
	case len(staleSrc) > 0:
		state = "DEGRADED (" + strings.Join(staleSrc, ", ") + " silent; check collector.log for 403s)"
	}
	fmt.Printf("\nCollector: %s\n", state)
	for _, src := range health.Sources {
		mark := ""
		if r.SourceStale(src, *sourceStale) {
			mark = "  <- STALE"
		}
		if t, ok := r.LastSeen[src]; ok {
			fmt.Printf("  %s last row %s IST (%s ago), %d rows in 24h%s\n", src, ist(t), health.Ago(now.Sub(t)), r.Rows24h[src], mark)
		} else {
			fmt.Printf("  %s no rows yet%s\n", src, mark)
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
	if isStale || len(staleSrc) > 0 {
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

// sendAlerts sends what health.Alerts decides and saves the state only after every message went out, so
// a failed send is retried by the next run.
func sendAlerts(r health.Report, mode, statePath string, stale, sourceStale, recent time.Duration) error {
	var out interface {
		Send(ctx context.Context, text string) (int64, error)
	}
	switch mode {
	case "print":
		out = notify.Printer{W: os.Stdout}
	case "telegram":
		tg := notify.NewTelegram(os.Getenv("TELEGRAM_BOT_TOKEN"), os.Getenv("TELEGRAM_CHAT_ID"))
		if err := tg.Check(); err != nil {
			return err
		}
		out = tg
	default:
		return fmt.Errorf("unknown -alert %q; use off, print or telegram", mode)
	}
	var st health.AlertState
	if b, err := os.ReadFile(statePath); err == nil {
		if err := json.Unmarshal(b, &st); err != nil {
			return fmt.Errorf("state %s: %w", statePath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	msgs, next := health.Alerts(r, st, stale, sourceStale, recent)
	for _, m := range msgs {
		if _, err := out.Send(context.Background(), m); err != nil {
			return err
		}
		fmt.Printf("%s sent: %s\n", time.Now().In(health.IST).Format("2006-01-02 15:04"), m)
	}
	if reflect.DeepEqual(next, st) {
		return nil
	}
	b, _ := json.Marshal(next)
	return os.WriteFile(statePath, b, 0o644)
}
