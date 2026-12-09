package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Paper trades settled on Upstox 5-minute candles. Two kinds share the table:
//   - live (D-101): alerts during market hours enter at the Upstox live price at alert time;
//   - next_open (D-104): alerts outside market hours enter at the open of the first session from
//     entry_day; entry_price and entry_ms are 0 / the posting time until that session is settled.
//
// Both exit at a target, a stop-loss or that day's close. The daily-bar outcomes (scorecard) are separate.
const liveTradesSchema = `
CREATE TABLE IF NOT EXISTS live_trades (
  signal_id         INTEGER PRIMARY KEY REFERENCES signals(id),
  direction         TEXT NOT NULL,          -- up | down
  instrument_key    TEXT NOT NULL,          -- Upstox key, e.g. NSE_EQ|INE238A01034
  entry_price       REAL NOT NULL,
  entry_ms          INTEGER NOT NULL,       -- time of the entry price (next_open: posting time until settled)
  chat_id           TEXT NOT NULL DEFAULT '',
  message_id        INTEGER NOT NULL DEFAULT 0,
  exit_price        REAL,
  exit_ms           INTEGER,
  exit_reason       TEXT NOT NULL DEFAULT '', -- target | stop | ambiguous | close | no_data | not_traded
  trade_pct         REAL,                     -- signed return minus costs
  result_message_id INTEGER,
  settled_ms        INTEGER
);`

// Trade kinds in live_trades.
const (
	KindLive     = "live"
	KindNextOpen = "next_open"
)

var liveTradeColumns = []struct{ name, def string }{
	{"kind", "TEXT NOT NULL DEFAULT 'live'"},
	{"entry_day", "TEXT NOT NULL DEFAULT ''"}, // next_open: first possible session, YYYY-MM-DD (IST)
}

func ensureLiveTrades(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, liveTradesSchema); err != nil {
		return err
	}
	return addColumns(ctx, db, "live_trades", liveTradeColumns)
}

type LiveTrade struct {
	SignalID      int64
	Kind          string // KindLive or KindNextOpen ("" = live)
	EntryDay      string // next_open: YYYY-MM-DD
	Direction     string
	InstrumentKey string
	EntryPrice    float64
	EntryMs       int64
	ChatID        string
	MessageID     int64
	Company       string
	Source        string
}

// OpenLiveTrade records a paper-trade entry settled on Upstox prices.
func (s *SQLite) OpenLiveTrade(ctx context.Context, t LiveTrade) error {
	if err := ensureLiveTrades(ctx, s.db); err != nil {
		return err
	}
	if t.Kind == "" {
		t.Kind = KindLive
	}
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO live_trades (signal_id, kind, entry_day, direction, instrument_key, entry_price, entry_ms, chat_id, message_id)
 VALUES (?,?,?,?,?,?,?,?,?)`, t.SignalID, t.Kind, t.EntryDay, t.Direction, t.InstrumentKey, t.EntryPrice, t.EntryMs, t.ChatID, t.MessageID)
	return err
}

// UnsettledLiveTrades lists trades without a result, oldest first.
func (s *SQLite) UnsettledLiveTrades(ctx context.Context) ([]LiveTrade, error) {
	if err := ensureLiveTrades(ctx, s.db); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT lt.signal_id, lt.kind, lt.entry_day, lt.direction, lt.instrument_key, lt.entry_price, lt.entry_ms,
 lt.chat_id, lt.message_id, COALESCE(a.company,''), a.source
 FROM live_trades lt JOIN signals sg ON sg.id = lt.signal_id JOIN announcements a ON a.id = sg.announcement_id
 WHERE lt.settled_ms IS NULL ORDER BY lt.entry_ms, lt.signal_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LiveTrade
	for rows.Next() {
		var t LiveTrade
		if err := rows.Scan(&t.SignalID, &t.Kind, &t.EntryDay, &t.Direction, &t.InstrumentKey, &t.EntryPrice, &t.EntryMs,
			&t.ChatID, &t.MessageID, &t.Company, &t.Source); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SetEntryDay moves a next_open trade's first possible session (the planned day was an exchange holiday).
func (s *SQLite) SetEntryDay(ctx context.Context, signalID int64, day string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE live_trades SET entry_day = ? WHERE signal_id = ? AND settled_ms IS NULL`, day, signalID)
	return err
}

// Settlement is the outcome of a trade. Entry/EntryMs > 0 replace the stored entry (a next_open trade
// learns its entry price when it is settled). Reason no_data or not_traded means no trade was judged.
type Settlement struct {
	Entry       float64
	EntryMs     int64
	Exit        float64
	ExitMs      int64
	Reason      string
	TradePct    float64
	ResultMsgID int64
}

// Judged reports whether a trade was actually made and judged.
func (st Settlement) Judged() bool { return st.Reason != "no_data" && st.Reason != "not_traded" }

// SettleLiveTrade stores the result.
func (s *SQLite) SettleLiveTrade(ctx context.Context, signalID int64, st Settlement, now time.Time) error {
	var px, pct, ems any
	if st.Judged() {
		px, pct, ems = st.Exit, st.TradePct, st.ExitMs
	}
	_, err := s.db.ExecContext(ctx, `UPDATE live_trades SET
 entry_price = CASE WHEN ? > 0 THEN ? ELSE entry_price END, entry_ms = CASE WHEN ? > 0 THEN ? ELSE entry_ms END,
 exit_price = ?, exit_ms = ?, exit_reason = ?, trade_pct = ?, result_message_id = ?, settled_ms = ?
 WHERE signal_id = ?`, st.Entry, st.Entry, st.EntryMs, st.EntryMs, px, ems, st.Reason, pct, st.ResultMsgID, now.UnixMilli(), signalID)
	return err
}

// ISINFor finds a filing's ISIN (G2, D-107). In order: the Upstox instrument list by NSE symbol or BSE scrip
// code (current, so it also replaces an outdated ISIN in the filing after a split or merger); the filing's
// own ISIN; the latest bhavcopy ISIN of the symbol or scrip code. BSE announcements carry no ISIN, and the
// NSE RSS feed sometimes carries an old one. "" = not found.
func (s *SQLite) ISINFor(ctx context.Context, isin, symbol, scrip string) (string, error) {
	codes := [][2]string{{"NSE", strings.TrimSpace(symbol)}, {"BSE", strings.TrimSpace(scrip)}}
	for _, q := range codes {
		if q[1] == "" {
			continue
		}
		var got string
		err := s.db.QueryRowContext(ctx, `SELECT isin FROM instruments WHERE exchange = ? AND code = ?`, q[0], q[1]).Scan(&got)
		if err == nil && got != "" {
			return got, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) && !strings.Contains(err.Error(), "no such table") {
			return "", err
		}
	}
	if isin = strings.TrimSpace(isin); isin != "" {
		return isin, nil
	}
	for _, q := range codes {
		if q[1] == "" {
			continue
		}
		var got string
		err := s.db.QueryRowContext(ctx, `SELECT isin FROM prices WHERE src = ? AND code = ? AND isin != '' ORDER BY date DESC LIMIT 1`, q[0], q[1]).Scan(&got)
		if err == nil && got != "" {
			return got, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) && !strings.Contains(err.Error(), "no such table") {
			return "", err
		}
	}
	return "", nil
}
