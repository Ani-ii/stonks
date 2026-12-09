package store

import (
	"context"
	"testing"
	"time"
)

func TestLiveTrades(t *testing.T) {
	ctx := context.Background()
	db, e := openEvalDB(t)
	s := New(db)
	sigID := addSignal(t, db, 1, "BSE", "", "500000", "Live Ltd", "up", "m1", time.Now().UnixMilli())
	if _, err := s.db.ExecContext(ctx, `INSERT INTO prices (src, code, date, isin, open, high, low, close) VALUES ('BSE','500000','2026-12-08','INE000X01011',1,1,1,1)`); err != nil {
		t.Fatal(err)
	}
	if isin, _ := s.ISINFor(ctx, "", "", "500000"); isin != "INE000X01011" {
		t.Errorf("ISIN from bhavcopy = %q", isin)
	}
	if isin, _ := s.ISINFor(ctx, "INE111", "", "500000"); isin != "INE111" {
		t.Errorf("own ISIN must win: %q", isin)
	}
	if isin, _ := s.ISINFor(ctx, "", "NOPE", ""); isin != "" {
		t.Errorf("unknown symbol: %q", isin)
	}

	if err := s.OpenLiveTrade(ctx, LiveTrade{SignalID: sigID, Direction: "up", InstrumentKey: "NSE_EQ|X", EntryPrice: 100, EntryMs: 1, ChatID: "c", MessageID: 5}); err != nil {
		t.Fatal(err)
	}
	open, err := e.OpenTrades(ctx, "")
	if err != nil || len(open) != 1 || !open[0].Live || open[0].Entry != 100 || !open[0].EntryExact {
		t.Fatalf("open %+v %v", open, err)
	}
	u, err := s.UnsettledLiveTrades(ctx)
	if err != nil || len(u) != 1 || u[0].MessageID != 5 || u[0].Company == "" {
		t.Fatalf("unsettled %+v %v", u, err)
	}
	if err := s.SettleLiveTrade(ctx, sigID, 101, 2, "close", 0.7, 9, time.Now()); err != nil {
		t.Fatal(err)
	}
	closed, err := e.ClosedTrades(ctx, "")
	if err != nil || len(closed) != 1 || !closed[0].Live || !closed[0].Traded || closed[0].TradePct != 0.7 {
		t.Fatalf("closed %+v %v", closed, err)
	}
	if u, _ := s.UnsettledLiveTrades(ctx); len(u) != 0 {
		t.Error("settled trade still listed")
	}
}
