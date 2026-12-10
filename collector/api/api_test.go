package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"stonks/store"
)

var ist = time.FixedZone("IST", 5*3600+30*60)

// newDB builds a database with two signals: #1 a results filing (scored OK, hit) and #2 a non-results
// filing without an outcome. Prices exist for ACME for 25 sessions before the filing.
func newDB(t *testing.T, withEval bool) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	schema, err := os.ReadFile("../store/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	pub := time.Date(2026, 11, 27, 18, 0, 0, 0, ist) // Friday after the close
	exec(`INSERT INTO announcements (id, source, source_id, symbol, isin, company, category, disseminated_ms, first_seen_ms, raw_json)
 VALUES (1,'NSE','n1','ACME','INE001','Acme Ltd','Financial Results',?,?,'{}'), (2,'BSE','b1',NULL,NULL,'Beta Ltd','Award of Order',?,?,'{}')`,
		pub.UnixMilli(), pub.UnixMilli()+40000, pub.UnixMilli(), pub.UnixMilli()+30000)
	exec(`INSERT INTO signals (id, announcement_id, model, direction, confidence, materiality, reason, flags, model_direction, extraction_json, created_ms)
 VALUES (1,1,'m','up',0.8,'high','profit up','mixed_profit_revenue','down','{"is_results":true,"net_profit":{"current":10,"year_ago":5}}',?),
        (2,2,'m','down',0.6,'medium','order lost','','',NULL,?)`, pub.UnixMilli()+60000, pub.UnixMilli()+90000)
	if withEval {
		ev := store.NewEval(db)
		if err := ev.EnsureSchema(t.Context()); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO outcomes (signal_id, evaluated_ms, status, entry_date, label, hit, gap_pct, excess_total_pct, exit_reason, trade_pct)
 VALUES (1, 1, 'OK', '2026-11-30', 'UP', 1, 3.5, 4.1, 'target', 2.2)`)
		d := time.Date(2026, 10, 1, 0, 0, 0, 0, ist)
		for n := 0; n < 25; d = d.AddDate(0, 0, 1) {
			if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
				continue
			}
			c := 100 + float64(n)
			exec(`INSERT INTO prices (src, code, date, isin, open, high, low, close, volume) VALUES ('NSE','ACME',?,'INE001',?,?,?,?,1000)`,
				d.Format("2006-01-02"), c, c+1, c-1, c)
			n++
		}
		// A bar on the entry day (after the filing) must never be used.
		exec(`INSERT INTO prices (src, code, date, isin, open, high, low, close, volume) VALUES ('NSE','ACME','2026-11-30','INE001',500,500,500,500,1)`)
	}
	db.Close()
	ro, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ro.Close() })
	return ro, path
}

func get(t *testing.T, h http.Handler, url string, wantCode int, into any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url, nil))
	if rec.Code != wantCode {
		t.Fatalf("%s: code %d want %d: %s", url, rec.Code, wantCode, rec.Body)
	}
	if into != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
			t.Fatalf("%s: %v\n%s", url, err, rec.Body)
		}
	}
}

func TestListAndGetSignals(t *testing.T) {
	db, _ := newDB(t, true)
	h := New(db).Handler()

	var list struct {
		SchemaVersion int      `json:"schema_version"`
		Count         int      `json:"count"`
		Signals       []Signal `json:"signals"`
	}
	get(t, h, "/v1/signals", 200, &list)
	if list.SchemaVersion != 1 || list.Count != 2 || list.Signals[0].ID != 2 || list.Signals[1].ID != 1 {
		t.Fatalf("list (newest first): %+v", list)
	}

	var s Signal
	get(t, h, "/v1/signals/1", 200, &s)
	if s.Direction != "UP" || s.ModelDirection != "DOWN" || !s.IsResults || s.Horizon != Horizon || len(s.Flags) != 1 ||
		s.Filing.Symbol != "ACME" || s.Filing.Company != "Acme Ltd" {
		t.Fatalf("signal 1: %+v", s)
	}
	if got := s.Times.FirstSeen.Sub(s.Times.Exchange); got != 40*time.Second || s.Times.Notified != nil {
		t.Fatalf("times: %+v", s.Times)
	}
	if s.Outcome == nil || s.Outcome.Status != "OK" || !s.Outcome.Hit || s.Outcome.TradePct != 2.2 {
		t.Fatalf("outcome: %+v", s.Outcome)
	}
	// Pre-move uses closes up to the filing day only: last close 124 (25th session), never the 500 entry-day bar.
	if s.PreMove == nil || s.PreMove.AsOf == "2026-11-30" || s.PreMove.Return1D == nil || s.PreMove.Return20D == nil {
		t.Fatalf("pre-move: %+v", s.PreMove)
	}
	if want := (124.0/123.0 - 1) * 100; *s.PreMove.Return1D-want > 1e-9 || want-*s.PreMove.Return1D > 1e-9 {
		t.Fatalf("return 1d %v want %v", *s.PreMove.Return1D, want)
	}
	if s.BucketAccuracy == nil || s.BucketAccuracy.Group != "results filings" || s.BucketAccuracy.N != 1 || s.BucketAccuracy.HitRate != 1 || s.BucketAccuracy.Note == "" {
		t.Fatalf("bucket accuracy: %+v", s.BucketAccuracy)
	}

	var s2 Signal
	get(t, h, "/v1/signals/2", 200, &s2)
	if s2.Outcome != nil || s2.PreMove != nil || s2.IsResults || s2.BucketAccuracy == nil || s2.BucketAccuracy.N != 0 || len(s2.Flags) != 0 {
		t.Fatalf("signal 2: %+v", s2)
	}

	get(t, h, "/v1/signals?direction=up", 200, &list)
	if list.Count != 1 || list.Signals[0].ID != 1 {
		t.Fatalf("direction filter: %+v", list)
	}
	get(t, h, "/v1/signals?since="+time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339), 200, &list)
	if list.Count != 0 || list.Signals == nil {
		t.Fatalf("since filter must give an empty array: %+v", list)
	}
	get(t, h, "/v1/signals?limit=1", 200, &list)
	if list.Count != 1 {
		t.Fatalf("limit: %+v", list)
	}
	for _, bad := range []string{"/v1/signals?since=yesterday", "/v1/signals?limit=0", "/v1/signals?direction=sideways", "/v1/signals/x"} {
		get(t, h, bad, 400, nil)
	}
	get(t, h, "/v1/signals/99", 404, nil)
	get(t, h, "/healthz", 200, nil)
}

func TestScorecardEndpoint(t *testing.T) {
	db, _ := newDB(t, true)
	h := New(db).Handler()
	get(t, h, "/v1/scorecard", 400, nil)
	var out struct {
		Model string `json:"model"`
		Card  struct {
			Outcomes int         `json:"outcomes"`
			Groups   []groupJSON `json:"groups"`
		} `json:"card"`
	}
	get(t, h, "/v1/scorecard?model=m", 200, &out)
	if out.Model != "m" || out.Card.Outcomes != 1 || len(out.Card.Groups) < 3 || out.Card.Groups[0].N != 1 || out.Card.Groups[1].ProfitUpHits != 1 {
		t.Fatalf("scorecard: %+v", out)
	}
}

func TestWorksBeforeEvaluatorEverRan(t *testing.T) {
	db, _ := newDB(t, false) // no outcomes/prices tables, read-only: must not try to create them
	h := New(db).Handler()
	var s Signal
	get(t, h, "/v1/signals/1", 200, &s)
	if s.Outcome != nil || s.PreMove != nil || s.BucketAccuracy != nil {
		t.Fatalf("no evaluator tables: %+v", s)
	}
	var sc map[string]any
	get(t, h, "/v1/scorecard?model=m", 200, &sc)
	if fmt.Sprint(sc["card"].(map[string]any)["outcomes"]) != "0" {
		t.Fatalf("empty scorecard: %v", sc)
	}
}

// The pre-move features stored with the signal (bonus/split adjusted, D-111) win over the raw daily prices.
func TestStoredPreMoveWins(t *testing.T) {
	ro, path := newDB(t, true)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO ml_rows (signal_id, feature_version, features_json, snapshot_ms)
 VALUES (1, 1, '{"pre_as_of":"2026-11-27","pre_1d_pct":1.5,"pre_5d_pct":null}', 1)`); err != nil {
		t.Fatal(err)
	}
	var s Signal
	get(t, New(ro).Handler(), "/v1/signals/1", 200, &s)
	if s.PreMove == nil || s.PreMove.AsOf != "2026-11-27" || s.PreMove.Return1D == nil || *s.PreMove.Return1D != 1.5 || s.PreMove.Return5D != nil {
		t.Fatalf("pre-move: %+v", s.PreMove)
	}
}
