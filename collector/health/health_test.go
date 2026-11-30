package health

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"stonks/store"
)

func ist(y int, mo time.Month, d, h, mi int) time.Time { return time.Date(y, mo, d, h, mi, 0, 0, IST) }

// 2026-11-27 is a Friday, 28/29 the weekend, 30 a Monday.
func TestBusyOverlap(t *testing.T) {
	cases := []struct {
		a, b time.Time
		want time.Duration
	}{
		{ist(2026, 11, 27, 10, 0), ist(2026, 11, 27, 11, 30), 90 * time.Minute},   // inside
		{ist(2026, 11, 27, 7, 0), ist(2026, 11, 27, 9, 30), 30 * time.Minute},     // starts before 09:00
		{ist(2026, 11, 27, 20, 0), ist(2026, 11, 27, 23, 0), 60 * time.Minute},    // ends after 21:00
		{ist(2026, 11, 27, 22, 0), ist(2026, 11, 30, 8, 0), 0},                    // night + weekend
		{ist(2026, 11, 27, 20, 0), ist(2026, 11, 30, 10, 0), 2 * time.Hour},       // Fri 1 h + Mon 1 h
		{ist(2026, 11, 1, 11, 25), ist(2026, 11, 30, 23, 9), 21 * 12 * time.Hour}, // the November outage: Sun 1 Nov to Mon 30 Nov = 21 weekdays
		{ist(2026, 11, 27, 11, 0), ist(2026, 11, 27, 10, 0), 0},                   // reversed
	}
	for i, c := range cases {
		if got := BusyOverlap(c.a, c.b); got != c.want {
			t.Errorf("case %d: got %v want %v", i, got, c.want)
		}
	}
}

func TestFindGapsIncludingOngoing(t *testing.T) {
	ms := func(t time.Time) int64 { return t.UnixMilli() }
	seen := []int64{
		ms(ist(2026, 11, 27, 10, 0)),
		ms(ist(2026, 11, 27, 10, 20)), // 20 min: normal
		ms(ist(2026, 11, 27, 11, 30)), // 70 min: gap
		ms(ist(2026, 11, 27, 22, 0)),  // 9h30 wall clock, 9h30 busy (11:30-21:00): gap
	}
	now := ist(2026, 11, 30, 9, 20) // weekend then 20 busy minutes on Monday: below 30 min
	gaps := FindGaps(seen, now, 30*time.Minute)
	if len(gaps) != 2 || gaps[0].Busy != 70*time.Minute || gaps[1].Busy != 9*time.Hour+30*time.Minute {
		t.Fatalf("gaps: %+v", gaps)
	}
	gaps = FindGaps(seen, ist(2026, 11, 30, 10, 0), 30*time.Minute) // now 60 busy minutes: ongoing gap
	if len(gaps) != 3 || gaps[2].Busy != time.Hour || !gaps[2].To.Equal(ist(2026, 11, 30, 10, 0)) {
		t.Fatalf("ongoing gap: %+v", gaps)
	}
	if FindGaps(nil, ist(2026, 11, 30, 10, 0), time.Minute) != nil {
		t.Fatal("no rows: no gaps")
	}
}

func TestBuildAndStale(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "h.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	now := ist(2026, 11, 30, 12, 0)
	// Collector-only database: no runner or evaluator tables yet.
	if _, err := db.Exec(`CREATE TABLE announcements (id INTEGER PRIMARY KEY, source TEXT, source_id TEXT,
 company TEXT, disseminated_ms INTEGER, first_seen_ms INTEGER)`); err != nil {
		t.Fatal(err)
	}
	add := func(id int64, src string, seen time.Time) {
		if _, err := db.Exec(`INSERT INTO announcements (id, source, source_id, company, disseminated_ms, first_seen_ms) VALUES (?,?,?,?,?,?)`,
			id, src, src+"x"+time.Now().String()+string(rune(id)), "C", seen.UnixMilli(), seen.UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	add(1, "BSE", ist(2026, 11, 1, 11, 25)) // before the lookback: anchors the long gap
	add(2, "NSE", ist(2026, 11, 30, 11, 50))
	add(3, "BSE", ist(2026, 11, 30, 11, 55))

	r, err := Build(ctx, db, now, 14*24*time.Hour, 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if r.HasRunner || r.HasEval || r.Rows24h["NSE"] != 1 || r.Rows24h["BSE"] != 1 {
		t.Fatalf("collector-only report: %+v", r)
	}
	if len(r.Gaps) != 1 || !r.Gaps[0].From.Equal(ist(2026, 11, 1, 11, 25)) || !r.Gaps[0].To.Equal(ist(2026, 11, 30, 11, 50)) {
		t.Fatalf("gaps: %+v", r.Gaps)
	}
	if r.Stale(15 * time.Minute) {
		t.Fatal("5 minutes old must not be stale")
	}
	r.Now = ist(2026, 11, 30, 12, 30)
	if !r.Stale(15 * time.Minute) {
		t.Fatal("35 busy minutes old must be stale")
	}
	r.Now = ist(2026, 11, 30, 23, 0) // after hours: 3h05 of busy silence still counts
	if !r.Stale(15 * time.Minute) {
		t.Fatal("silence that covered busy hours must be stale")
	}
}

func TestBuildWithRunnerAndEvaluatorTables(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "h.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	schema, err := os.ReadFile("../store/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	if err := store.NewEval(db).EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	now := ist(2026, 11, 30, 20, 0)
	ms := now.Add(-time.Hour).UnixMilli()
	for i, src := range []string{"BSE", "BSE", "NSE"} {
		if _, err := db.Exec(`INSERT INTO announcements (id, source, source_id, company, disseminated_ms, first_seen_ms, raw_json) VALUES (?,?,?,?,?,?,'{}')`,
			i+1, src, src+string(rune('a'+i)), "C", ms, ms); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO triage VALUES (1,'ANALYZE','r',?), (2,'ANALYZE','r',?), (3,'SKIP','r',?)`, ms, ms, ms)
	exec(`INSERT INTO signals (id, announcement_id, model, direction, confidence, materiality, reason, created_ms, notified_ms)
 VALUES (1, 1, 'm', 'up', 0.8, 'high', 'r', ?, ?)`, ms, ms)
	exec(`INSERT INTO outcomes (signal_id, evaluated_ms, status) VALUES (1, ?, 'NO_PRICES')`, ms)
	exec(`INSERT INTO price_days (src, date, status, rows, fetched_ms) VALUES ('NSE','2026-11-27','OK',10,1), ('NSE','2026-11-30','NOT_FOUND',0,1)`)

	r, err := Build(ctx, db, now, 24*time.Hour, 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !r.HasRunner || !r.HasEval || r.Triage24h["ANALYZE"] != 2 || r.Triage24h["SKIP"] != 1 || r.PendingAnalyze != 1 {
		t.Fatalf("runner part: %+v", r)
	}
	if r.Signals24h["up"] != 1 || r.Alerts24h != 1 || !r.LastSignal.Equal(time.UnixMilli(ms)) {
		t.Fatalf("signals part: %+v", r)
	}
	if r.Outcomes["NO_PRICES"] != 1 || r.Unscored != 0 || r.LastPrice["NSE"] != "2026-11-27" {
		t.Fatalf("evaluator part: %+v", r)
	}
}

func TestAgo(t *testing.T) {
	for d, want := range map[time.Duration]string{
		45 * time.Second: "45s", 12 * time.Minute: "12m", 3*time.Hour + 10*time.Minute: "3h10m", 98 * time.Hour: "4d2h",
	} {
		if got := Ago(d); got != want {
			t.Errorf("%v: %s want %s", d, got, want)
		}
	}
}
