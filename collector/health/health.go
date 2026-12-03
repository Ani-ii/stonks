// Package health answers "is the pipeline working?" from the database alone (D-087): how fresh the
// collector's data is, where it has gaps, and what the runner and evaluator have done. Read-only.
package health

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"
)

var IST = time.FixedZone("IST", 5*3600+30*60)

// Busy hours: weekdays 09:00-21:00 IST. On the first full day (26 Oct) the longest quiet spell inside
// these hours was 22.6 minutes, so a longer silence here almost certainly means the collector was down.
const (
	BusyStartMin = 9 * 60
	BusyEndMin   = 21 * 60
)

// BusyOverlap returns how much of [a, b) falls inside weekday busy hours (IST).
func BusyOverlap(a, b time.Time) time.Duration {
	if !b.After(a) {
		return 0
	}
	a, b = a.In(IST), b.In(IST)
	var total time.Duration
	day := time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, IST)
	for ; day.Before(b); day = day.AddDate(0, 0, 1) {
		if wd := day.Weekday(); wd == time.Saturday || wd == time.Sunday {
			continue
		}
		s := day.Add(BusyStartMin * time.Minute)
		e := day.Add(BusyEndMin * time.Minute)
		if a.After(s) {
			s = a
		}
		if b.Before(e) {
			e = b
		}
		if e.After(s) {
			total += e.Sub(s)
		}
	}
	return total
}

type Gap struct {
	From, To time.Time     // last row seen before the gap, first row after it (or the check time)
	Busy     time.Duration // part of the gap inside busy hours
}

// FindGaps returns silences between consecutive first-seen times (sorted ascending, Unix ms) whose
// busy-hours part is at least minBusy. The span from the last row to now counts too (an ongoing gap).
func FindGaps(seenMs []int64, now time.Time, minBusy time.Duration) []Gap {
	var out []Gap
	check := func(a, b time.Time) {
		if busy := BusyOverlap(a, b); busy >= minBusy {
			out = append(out, Gap{From: a, To: b, Busy: busy})
		}
	}
	for i := 1; i < len(seenMs); i++ {
		check(time.UnixMilli(seenMs[i-1]), time.UnixMilli(seenMs[i]))
	}
	if n := len(seenMs); n > 0 {
		check(time.UnixMilli(seenMs[n-1]), now)
	}
	return out
}

// Report is everything cmd/status prints.
type Report struct {
	Now            time.Time
	LastSeen       map[string]time.Time // per source, newest first_seen
	Rows24h        map[string]int       // per source, first seen in the last 24 h
	Gaps           []Gap                // within the lookback
	HasRunner      bool                 // triage/signals tables exist
	Triage24h      map[string]int       // decision -> count, updated in the last 24 h
	PendingAnalyze int                  // ANALYZE rows without a signal (all time)
	Signals24h     map[string]int       // direction -> count, created in the last 24 h
	LastSignal     time.Time
	Alerts24h      int               // signals with notified_ms in the last 24 h (Telegram or printed)
	HasEval        bool              // outcomes/prices tables exist
	Outcomes       map[string]int    // status -> count (all time)
	Unscored       int               // signals with no outcome
	LastPrice      map[string]string // source -> newest OK price date
}

func tableExists(ctx context.Context, db *sql.DB, name string) (bool, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n)
	return n > 0, err
}

func countBy(ctx context.Context, db *sql.DB, q string, args ...any) (map[string]int, error) {
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]int{}
	for rows.Next() {
		var k sql.NullString
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		m[k.String] = n
	}
	return m, rows.Err()
}

// Build reads the database. lookback bounds the gap search; minGap is the busy-hours silence that counts.
func Build(ctx context.Context, db *sql.DB, now time.Time, lookback, minGap time.Duration) (Report, error) {
	r := Report{Now: now, LastSeen: map[string]time.Time{}}
	dayAgo := now.Add(-24 * time.Hour).UnixMilli()

	rows, err := db.QueryContext(ctx, `SELECT source, MAX(first_seen_ms) FROM announcements GROUP BY source`)
	if err != nil {
		return r, err
	}
	for rows.Next() {
		var src string
		var ms int64
		if err := rows.Scan(&src, &ms); err != nil {
			rows.Close()
			return r, err
		}
		r.LastSeen[src] = time.UnixMilli(ms)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return r, err
	}
	if r.Rows24h, err = countBy(ctx, db, `SELECT source, COUNT(*) FROM announcements WHERE first_seen_ms >= ? GROUP BY source`, dayAgo); err != nil {
		return r, err
	}

	from := now.Add(-lookback).UnixMilli()
	var seen []int64
	// The last row before the window anchors a gap that started before it.
	var anchor sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT MAX(first_seen_ms) FROM announcements WHERE first_seen_ms < ?`, from).Scan(&anchor); err != nil {
		return r, err
	}
	if anchor.Valid {
		seen = append(seen, anchor.Int64)
	}
	trs, err := db.QueryContext(ctx, `SELECT first_seen_ms FROM announcements WHERE first_seen_ms >= ? ORDER BY first_seen_ms`, from)
	if err != nil {
		return r, err
	}
	for trs.Next() {
		var ms int64
		if err := trs.Scan(&ms); err != nil {
			trs.Close()
			return r, err
		}
		seen = append(seen, ms)
	}
	trs.Close()
	if err := trs.Err(); err != nil {
		return r, err
	}
	r.Gaps = FindGaps(seen, now, minGap)

	if r.HasRunner, err = tableExists(ctx, db, "signals"); err != nil {
		return r, err
	}
	if ok, err := tableExists(ctx, db, "triage"); err != nil {
		return r, err
	} else if !ok {
		r.HasRunner = false
	}
	if r.HasRunner {
		if r.Triage24h, err = countBy(ctx, db, `SELECT decision, COUNT(*) FROM triage WHERE updated_ms >= ? GROUP BY decision`, dayAgo); err != nil {
			return r, err
		}
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM triage t LEFT JOIN signals s ON s.announcement_id = t.announcement_id
 WHERE t.decision = 'ANALYZE' AND s.id IS NULL`).Scan(&r.PendingAnalyze); err != nil {
			return r, err
		}
		if r.Signals24h, err = countBy(ctx, db, `SELECT LOWER(direction), COUNT(*) FROM signals WHERE created_ms >= ? GROUP BY LOWER(direction)`, dayAgo); err != nil {
			return r, err
		}
		var last sql.NullInt64
		if err := db.QueryRowContext(ctx, `SELECT MAX(created_ms) FROM signals`).Scan(&last); err != nil {
			return r, err
		}
		if last.Valid {
			r.LastSignal = time.UnixMilli(last.Int64)
		}
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM signals WHERE notified_ms >= ?`, dayAgo).Scan(&r.Alerts24h); err != nil {
			return r, err
		}
	}

	if r.HasEval, err = tableExists(ctx, db, "outcomes"); err != nil {
		return r, err
	}
	if r.HasEval {
		if r.Outcomes, err = countBy(ctx, db, `SELECT status, COUNT(*) FROM outcomes GROUP BY status`); err != nil {
			return r, err
		}
		if r.HasRunner {
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM signals s LEFT JOIN outcomes o ON o.signal_id = s.id WHERE o.signal_id IS NULL`).Scan(&r.Unscored); err != nil {
				return r, err
			}
		}
		r.LastPrice = map[string]string{}
		prs, err := db.QueryContext(ctx, `SELECT src, MAX(date) FROM price_days WHERE status = 'OK' GROUP BY src`)
		if err == nil {
			for prs.Next() {
				var src, d string
				if err := prs.Scan(&src, &d); err == nil {
					r.LastPrice[src] = d
				}
			}
			prs.Close()
		}
	}
	return r, nil
}

// Stale reports whether the newest row is older than maxAge during busy hours. Outside busy hours (night,
// weekend) a quiet feed is normal, so only busy-hours silence counts.
func (r Report) Stale(maxAge time.Duration) bool {
	var newest time.Time
	for _, t := range r.LastSeen {
		if t.After(newest) {
			newest = t
		}
	}
	if newest.IsZero() {
		return true
	}
	return BusyOverlap(newest, r.Now) >= maxAge
}

// Sources are the exchanges the collector polls; each one is checked on its own (D-094).
var Sources = []string{"NSE", "BSE"}

// SourceStale reports whether one exchange has been silent for maxAge of busy hours (or has no rows at
// all). It catches one feed failing while the other still delivers, e.g. NSE answering 403 since 1 Dec
// while BSE kept working, which Stale alone cannot see.
func (r Report) SourceStale(src string, maxAge time.Duration) bool {
	t, ok := r.LastSeen[src]
	if !ok {
		return true
	}
	return BusyOverlap(t, r.Now) >= maxAge
}

// Sorted returns map keys in order, for stable printing.
func Sorted(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Ago formats a duration for people: 45s, 12m, 3h10m, 4d2h.
func Ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd%dh", int(d.Hours())/24, int(d.Hours())%24)
}
