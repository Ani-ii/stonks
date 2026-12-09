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
	if err := s.SettleLiveTrade(ctx, sigID, Settlement{Exit: 101, ExitMs: 2, Reason: "close", TradePct: 0.7, ResultMsgID: 9}, time.Now()); err != nil {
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

// D-104: next-open trades share live_trades; /open and /stats tell the kinds apart, and a not-traded
// session is closed but not counted as a trade.
func TestNextOpenTradesInStore(t *testing.T) {
	ctx := context.Background()
	db, e := openEvalDB(t)
	s := New(db)
	a := addSignal(t, db, 1, "NSE", "AAA", "", "Next Ltd", "up", "m1", time.Now().UnixMilli())
	b := addSignal(t, db, 2, "NSE", "BBB", "", "Halt Ltd", "down", "m1", time.Now().UnixMilli())
	for _, id := range []int64{a, b} {
		if err := s.OpenLiveTrade(ctx, LiveTrade{SignalID: id, Kind: KindNextOpen, EntryDay: "2026-12-10", Direction: "up", InstrumentKey: "K", EntryMs: 5}); err != nil {
			t.Fatal(err)
		}
	}
	open, err := e.OpenTrades(ctx, "m1")
	if err != nil || len(open) != 2 || open[0].Live || !open[0].Upstox || open[0].Entry != 0 || open[0].EntryExact || open[0].Symbol != "AAA" || open[0].EntryDay != "2026-12-10" {
		t.Fatalf("open %+v %v", open, err)
	}
	if err := s.SetEntryDay(ctx, a, "2026-12-11"); err != nil {
		t.Fatal(err)
	}
	u, _ := s.UnsettledLiveTrades(ctx)
	if len(u) != 2 || u[0].Kind != KindNextOpen || u[0].EntryDay != "2026-12-11" {
		t.Fatalf("unsettled %+v", u)
	}
	if err := s.SettleLiveTrade(ctx, a, Settlement{Entry: 200, EntryMs: 77, Exit: 205, ExitMs: 88, Reason: "target", TradePct: 2.2, ResultMsgID: 3}, time.UnixMilli(99)); err != nil {
		t.Fatal(err)
	}
	if err := s.SettleLiveTrade(ctx, b, Settlement{Reason: "not_traded"}, time.UnixMilli(100)); err != nil {
		t.Fatal(err)
	}
	var entry float64
	var entryMs int64
	db.QueryRow(`SELECT entry_price, entry_ms FROM live_trades WHERE signal_id = ?`, a).Scan(&entry, &entryMs)
	if entry != 200 || entryMs != 77 {
		t.Errorf("entry not stored at settlement: %v %v", entry, entryMs)
	}
	closed, err := e.ClosedTrades(ctx, "m1")
	if err != nil || len(closed) != 2 || closed[0].Live || closed[0].EOD || !closed[0].Traded || closed[0].TradePct != 2.2 ||
		closed[0].SettledMs != 99 || closed[1].Traded {
		t.Fatalf("closed %+v %v", closed, err)
	}
}

// A live_trades table from D-101 (no kind/entry_day) gets the new columns; its rows stay live trades.
func TestLiveTradesMigration(t *testing.T) {
	ctx := context.Background()
	db, e := openEvalDB(t)
	id := addSignal(t, db, 1, "NSE", "AAA", "", "Old Ltd", "up", "m1", time.Now().UnixMilli())
	if _, err := db.Exec(`DROP TABLE IF EXISTS live_trades`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE live_trades (signal_id INTEGER PRIMARY KEY, direction TEXT NOT NULL, instrument_key TEXT NOT NULL,
 entry_price REAL NOT NULL, entry_ms INTEGER NOT NULL, chat_id TEXT NOT NULL DEFAULT '', message_id INTEGER NOT NULL DEFAULT 0,
 exit_price REAL, exit_ms INTEGER, exit_reason TEXT NOT NULL DEFAULT '', trade_pct REAL, result_message_id INTEGER, settled_ms INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO live_trades (signal_id, direction, instrument_key, entry_price, entry_ms) VALUES (?, 'up', 'K', 100, 1)`, id); err != nil {
		t.Fatal(err)
	}
	if err := New(db).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	open, err := e.OpenTrades(ctx, "")
	if err != nil || len(open) != 1 || !open[0].Live || open[0].Entry != 100 {
		t.Fatalf("open %+v %v", open, err)
	}
}
