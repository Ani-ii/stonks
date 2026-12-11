package store

import (
	"context"
	"testing"
	"time"
)

func TestMLRows(t *testing.T) {
	ctx := context.Background()
	db, _ := openEvalDB(t)
	s := New(db)
	if err := s.Migrate(ctx); err != nil { // ml_rows from both Migrate and EnsureSchema, idempotent
		t.Fatal(err)
	}
	a := addSignal(t, db, 1, "NSE", "ACME", "", "Acme Ltd", "up", "m1", 1000)
	b := addSignal(t, db, 2, "BSE", "", "500000", "Beta Ltd", "neutral", "m1", 2000)
	if _, err := db.Exec(`UPDATE signals SET notified_ms = 5, extraction_json = '{"is_results":true}' WHERE id = ?`, a); err != nil {
		t.Fatal(err)
	}

	u, err := s.Unsnapshotted(ctx, 10)
	if err != nil || len(u) != 2 || u[0].SignalID != a || !u[0].Alerted || u[1].Alerted || u[0].ExtractionJSON == "" ||
		u[0].Row.A.Symbol != "ACME" || u[0].Row.A.DisseminatedAt.UnixMilli() != 1000 || u[1].Direction != "neutral" {
		t.Fatalf("unsnapshotted %+v %v", u, err)
	}
	now := time.UnixMilli(9000)
	if err := s.SaveFeatures(ctx, a, 1, `{"v":1}`, false, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveFeatures(ctx, a, 1, `{"v":2}`, true, now); err != nil { // second call: ignored
		t.Fatal(err)
	}
	if err := s.SaveFeatures(ctx, b, 1, `{"v":1}`, true, now); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.Unsnapshotted(ctx, 10); len(u) != 0 {
		t.Fatalf("still unsnapshotted: %+v", u)
	}

	p, err := s.PendingLabels(ctx, 10)
	if err != nil || len(p) != 2 || p[0].SignalID != a || p[0].Symbol != "ACME" || p[1].Scrip != "500000" || p[0].CreatedMs != 1000 {
		t.Fatalf("pending %+v %v", p, err)
	}
	n := 0.4
	if err := s.SaveLabel(ctx, a, MLLabel{Status: LabelOK, InstrumentKey: "NSE_EQ|X", SessionDay: "2026-12-08", Entry: 100, EntryMs: 7,
		LongExit: "close", LongPct: 0.9, ShortExit: "stop", ShortPct: -1.8, ClosePct: 1.2, NiftyPct: &n}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveLabel(ctx, b, MLLabel{Status: LabelNotTraded, Entry: 50, LongPct: 3}, now); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.PendingLabels(ctx, 10); len(p) != 0 {
		t.Fatalf("still pending: %+v", p)
	}

	done, err := s.LabelledOn(ctx, "2026-12-08")
	if err != nil || len(done) != 1 || done[0].Row.SignalID != a || done[0].Row.CreatedMs != 1000 || done[0].Label.ClosePct != 1.2 ||
		done[0].Label.NiftyPct == nil || *done[0].Label.NiftyPct != 0.4 || done[0].Label.EntryMs != 7 {
		t.Fatalf("labelled on 8 Dec: %+v %v", done, err)
	}
	if _, err := db.Exec(`INSERT INTO prices (src, code, date, isin, open, high, low, close, volume) VALUES
 ('NSE','ACME','2026-12-08','X',1,1,1,101.5,10), ('BSE','5','2026-12-08','X',1,1,1,101.7,10)`); err != nil {
		t.Fatal(err)
	}
	if c, err := s.OfficialClose(ctx, "NSE", "X", "2026-12-08"); err != nil || c != 101.5 {
		t.Errorf("official close %v %v", c, err)
	}
	if c, err := s.OfficialClose(ctx, "NSE", "X", "2026-12-09"); err != nil || c != 0 {
		t.Errorf("no price file: %v %v", c, err)
	}

	rows, err := s.MLExport(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatalf("export %+v %v", rows, err)
	}
	r := rows[0]
	if r.FeaturesJSON != `{"v":1}` || r.Backfilled || r.Status != LabelOK || r.Entry.Float64 != 100 || r.ShortPct.Float64 != -1.8 ||
		r.NiftyPct.Float64 != 0.4 || r.LongExit != "close" {
		t.Errorf("row a %+v", r)
	}
	if r := rows[1]; !r.Backfilled || r.Status != LabelNotTraded || r.Entry.Valid || r.LongPct.Valid || r.NiftyPct.Valid {
		t.Errorf("not-traded row must have no numbers: %+v", r)
	}
	c, err := s.MLCounts(ctx)
	if err != nil || c[LabelOK] != 1 || c[LabelNotTraded] != 1 {
		t.Errorf("counts %v %v", c, err)
	}

	// RetryLabels reopens only the given status.
	if n, err := s.RetryLabels(ctx, LabelNotTraded); err != nil || n != 1 {
		t.Fatalf("retry %d %v", n, err)
	}
	if p, _ := s.PendingLabels(ctx, 10); len(p) != 1 || p[0].SignalID != b {
		t.Errorf("after retry pending %+v", p)
	}
}
