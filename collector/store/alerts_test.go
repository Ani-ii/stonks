package store

import (
	"context"
	"testing"
	"time"

	"stonks/evaluator"
)

// D-098: chat ids are stored with alerts, paper trades are listed once their outcome is final, and the
// alert-column migration is idempotent.
func TestAlertChatsAndPaperTrades(t *testing.T) {
	ctx := context.Background()
	db, ev := openEvalDB(t)
	if err := ensureAlertColumns(ctx, db); err != nil { // second run (EnsureSchema already ran): no-op
		t.Fatal(err)
	}
	s := New(db)
	pub := time.Date(2026, 12, 3, 19, 0, 0, 0, time.FixedZone("IST", 5*3600+1800)).UnixMilli()
	s1 := addSignal(t, db, 1, "NSE", "ACME", "", "Acme Ltd", "up", "m1", pub)
	s2 := addSignal(t, db, 2, "BSE", "", "500001", "Beta Ltd", "down", "m1", pub+1000)
	s3 := addSignal(t, db, 3, "NSE", "GAMMA", "", "Gamma Ltd", "up", "m1", pub+2000) // alerted, no trade
	now := time.UnixMilli(pub + 5000)
	for i, id := range []int64{s1, s2, s3} {
		if err := s.MarkNotified(ctx, id, int64(100+i), "-200", now); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.MarkTradeOpened(ctx, s1, 700, "-400", now); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkTradeOpened(ctx, s2, 701, "-400", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	won := evaluator.Result{Status: "OK", Bucket: "after_close", EntryDate: "2026-12-04", Label: "UP", Hit: true, ExitReason: "target", TradePct: 2.2}
	for _, id := range []int64{s1, s3} {
		if err := ev.SaveOutcome(ctx, id, "NSE", won, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := ev.SaveOutcome(ctx, s2, "BSE", evaluator.Result{Status: "NO_PRICES"}, now); err != nil {
		t.Fatal(err)
	}

	v, err := ev.PendingVerdicts(ctx, "m1")
	if err != nil || len(v) != 2 || v[0].ChatID != "-200" || v[0].MessageID != 100 {
		t.Fatalf("verdicts must carry the alert's chat: %+v %v", v, err)
	}
	tr, err := ev.PendingTradeResults(ctx, "m1")
	if err != nil || len(tr) != 1 || tr[0].SignalID != s1 || tr[0].MessageID != 700 || tr[0].ChatID != "-400" || tr[0].TradePct != 2.2 {
		t.Fatalf("trade results (s2 waits for prices, s3 has no trade): %+v %v", tr, err)
	}
	if err := ev.MarkTradeResult(ctx, s1, 800, now); err != nil {
		t.Fatal(err)
	}
	if tr, _ = ev.PendingTradeResults(ctx, "m1"); len(tr) != 0 {
		t.Fatalf("after marking: %+v", tr)
	}
	if v, _ = ev.PendingVerdicts(ctx, "m1"); len(v) != 2 {
		t.Fatalf("a trade result must not mark the verdict: %+v", v)
	}
}

func TestOpenAndClosedTrades(t *testing.T) {
	ctx := context.Background()
	db, ev := openEvalDB(t)
	s := New(db)
	pub := time.Date(2026, 12, 3, 19, 0, 0, 0, time.FixedZone("IST", 5*3600+1800)).UnixMilli()
	s1 := addSignal(t, db, 1, "NSE", "ACME", "", "Acme Ltd", "up", "m1", pub)
	s2 := addSignal(t, db, 2, "BSE", "", "500001", "Beta Ltd", "down", "m1", pub+1000)
	s3 := addSignal(t, db, 3, "NSE", "GAMMA", "", "Gamma Ltd", "up", "m1", pub+2000)
	now := time.UnixMilli(pub + 5000)
	for i, id := range []int64{s1, s2, s3} {
		if err := s.MarkNotified(ctx, id, int64(100+i), "", now); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkTradeOpened(ctx, id, int64(700+i), "-400", now.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if err := ev.SaveOutcome(ctx, s1, "NSE", evaluator.Result{Status: "OK", EntryDate: "2026-12-04", ExitReason: "stop", TradePct: -1.8}, now); err != nil {
		t.Fatal(err)
	}
	if err := ev.SaveOutcome(ctx, s2, "BSE", evaluator.Result{Status: "NO_PRICES"}, now); err != nil {
		t.Fatal(err)
	}
	if err := ev.MarkTradeResult(ctx, s1, 900, now); err != nil {
		t.Fatal(err)
	}
	open, err := ev.OpenTrades(ctx, "m1")
	if err != nil || len(open) != 2 || open[0].SignalID != s2 || open[0].Status != "NO_PRICES" || open[0].Direction != "DOWN" ||
		open[1].SignalID != s3 || open[1].Status != "" || open[1].Company != "Gamma Ltd" {
		t.Fatalf("open trades: %+v %v", open, err)
	}
	closed, err := ev.ClosedTrades(ctx, "m1")
	if err != nil || len(closed) != 1 || !closed[0].Traded || closed[0].TradePct != -1.8 || closed[0].Direction != "UP" {
		t.Fatalf("closed trades: %+v %v", closed, err)
	}
	if o, _ := ev.OpenTrades(ctx, "m2"); len(o) != 0 {
		t.Fatalf("model filter: %+v", o)
	}
}
