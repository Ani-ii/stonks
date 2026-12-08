package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Live paper trades (D-101): alerts during market hours enter at the Upstox live price at alert time and
// exit at a target, a stop-loss or the same day's close, judged on 5-minute candles. Kept apart from the
// daily-bar outcomes so the scorecard and the D-098 trades are unchanged.
const liveTradesSchema = `
CREATE TABLE IF NOT EXISTS live_trades (
  signal_id         INTEGER PRIMARY KEY REFERENCES signals(id),
  direction         TEXT NOT NULL,          -- up | down
  instrument_key    TEXT NOT NULL,          -- Upstox key, e.g. NSE_EQ|INE238A01034
  entry_price       REAL NOT NULL,
  entry_ms          INTEGER NOT NULL,       -- time of the quote used as entry
  chat_id           TEXT NOT NULL DEFAULT '',
  message_id        INTEGER NOT NULL DEFAULT 0,
  exit_price        REAL,
  exit_ms           INTEGER,
  exit_reason       TEXT NOT NULL DEFAULT '', -- target | stop | ambiguous | close | no_data
  trade_pct         REAL,                     -- signed return minus costs
  result_message_id INTEGER,
  settled_ms        INTEGER
);`

func ensureLiveTrades(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, liveTradesSchema)
	return err
}

type LiveTrade struct {
	SignalID      int64
	Direction     string
	InstrumentKey string
	EntryPrice    float64
	EntryMs       int64
	ChatID        string
	MessageID     int64
	Company       string
	Source        string
}

// OpenLiveTrade records a live paper-trade entry.
func (s *SQLite) OpenLiveTrade(ctx context.Context, t LiveTrade) error {
	if err := ensureLiveTrades(ctx, s.db); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO live_trades (signal_id, direction, instrument_key, entry_price, entry_ms, chat_id, message_id)
 VALUES (?,?,?,?,?,?,?)`, t.SignalID, t.Direction, t.InstrumentKey, t.EntryPrice, t.EntryMs, t.ChatID, t.MessageID)
	return err
}

// UnsettledLiveTrades lists live trades without a result, oldest first.
func (s *SQLite) UnsettledLiveTrades(ctx context.Context) ([]LiveTrade, error) {
	if err := ensureLiveTrades(ctx, s.db); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT lt.signal_id, lt.direction, lt.instrument_key, lt.entry_price, lt.entry_ms, lt.chat_id, lt.message_id,
 COALESCE(a.company,''), a.source
 FROM live_trades lt JOIN signals sg ON sg.id = lt.signal_id JOIN announcements a ON a.id = sg.announcement_id
 WHERE lt.settled_ms IS NULL ORDER BY lt.entry_ms`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LiveTrade
	for rows.Next() {
		var t LiveTrade
		if err := rows.Scan(&t.SignalID, &t.Direction, &t.InstrumentKey, &t.EntryPrice, &t.EntryMs, &t.ChatID, &t.MessageID, &t.Company, &t.Source); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SettleLiveTrade stores the exit. exitPrice 0 with reason no_data means the trade could not be judged.
func (s *SQLite) SettleLiveTrade(ctx context.Context, signalID int64, exitPrice float64, exitMs int64, reason string, tradePct float64, resultMsgID int64, now time.Time) error {
	var px, pct, ems any
	if reason != "no_data" {
		px, pct, ems = exitPrice, tradePct, exitMs
	}
	_, err := s.db.ExecContext(ctx, `UPDATE live_trades SET exit_price = ?, exit_ms = ?, exit_reason = ?, trade_pct = ?, result_message_id = ?, settled_ms = ?
 WHERE signal_id = ?`, px, ems, reason, pct, resultMsgID, now.UnixMilli(), signalID)
	return err
}

// ISINFor finds a filing's ISIN: its own, else the latest bhavcopy ISIN of its NSE symbol or BSE scrip code
// (BSE announcements carry no ISIN; the NSE RSS feed mostly does).
func (s *SQLite) ISINFor(ctx context.Context, isin, symbol, scrip string) (string, error) {
	if isin = strings.TrimSpace(isin); isin != "" {
		return isin, nil
	}
	for _, q := range [][2]string{{"NSE", symbol}, {"BSE", scrip}} {
		if strings.TrimSpace(q[1]) == "" {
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
