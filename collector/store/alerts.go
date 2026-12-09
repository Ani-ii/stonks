package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// alertColumns are added to the alerts table after it was first created (D-098): which chat each alert
// went to, so its verdict is threaded in the same chat, and the paper-trade messages in the trades chat.
// An empty chat_id means the main chat (every alert sent before D-098).
var alertColumns = []struct{ name, def string }{
	{"chat_id", "TEXT NOT NULL DEFAULT ''"},
	{"trade_chat_id", "TEXT NOT NULL DEFAULT ''"},
	{"trade_message_id", "INTEGER NOT NULL DEFAULT 0"}, // 0 = only printed
	{"trade_ms", "INTEGER"},                            // when the paper-trade entry message was sent; NULL = none
	{"trade_result_ms", "INTEGER"},
	{"trade_result_message_id", "INTEGER"},
}

// ensureAlertColumns adds the D-098 columns to an existing alerts table. Safe to run on every start.
func ensureAlertColumns(ctx context.Context, db *sql.DB) error {
	return addColumns(ctx, db, "alerts", alertColumns)
}

// addColumns adds the missing columns to an existing table.
func addColumns(ctx context.Context, db *sql.DB, table string, cols []struct{ name, def string }) error {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var def sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &def, &pk); err != nil {
			rows.Close()
			return err
		}
		have[name] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, c := range cols {
		if have[c.name] {
			continue
		}
		// Collector and runner start together and may both add the column: losing that race is fine.
		if _, err := db.ExecContext(ctx, `ALTER TABLE `+table+` ADD COLUMN `+c.name+` `+c.def); err != nil &&
			!strings.Contains(err.Error(), "duplicate column name") {
			return err
		}
	}
	return nil
}

// MarkTradeOpened records the paper-trade entry message of an alerted signal (D-098), so its result can
// later be sent as a reply to it. Call after MarkNotified.
func (s *SQLite) MarkTradeOpened(ctx context.Context, signalID, messageID int64, chatID string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE alerts SET trade_message_id = ?, trade_chat_id = ?, trade_ms = ? WHERE signal_id = ?`,
		messageID, chatID, now.UnixMilli(), signalID)
	return err
}

// PendingTradeResults lists paper trades whose outcome is final (anything but NO_PRICES, which is retried)
// and whose result has not been sent, oldest first (D-098). MessageID and ChatID are those of the entry
// message, so the result is threaded under it.
func (e *Eval) PendingTradeResults(ctx context.Context, model string) ([]VerdictRow, error) {
	return e.pendingAlerts(ctx, `al.trade_message_id, al.trade_chat_id`,
		`al.trade_ms IS NOT NULL AND al.trade_result_ms IS NULL`, `al.trade_ms, al.signal_id`, model)
}

// MarkTradeResult records that the paper-trade result was sent.
func (e *Eval) MarkTradeResult(ctx context.Context, signalID, messageID int64, now time.Time) error {
	_, err := e.db.ExecContext(ctx, `UPDATE alerts SET trade_result_ms = ?, trade_result_message_id = ? WHERE signal_id = ?`,
		now.UnixMilli(), messageID, signalID)
	return err
}

// OpenTrade is a paper trade whose entry was posted and whose result has not been sent (D-099).
type OpenTrade struct {
	SignalID  int64
	Company   string
	Source    string
	Direction string // UP or DOWN
	PostedMs  int64
	Status    string // outcome status so far; '' = not scored yet, NO_PRICES = waiting for price files
	Live      bool   // live intraday trade (D-101): settles after today's close
	Upstox    bool   // next-open trade settled on Upstox prices at its entry day's close (D-104)
	EntryDay  string // Upstox next-open trade: first possible session, YYYY-MM-DD

	// For the entry price in /open: the filing time and the codes its ISIN is found from.
	FiledMs             int64
	ISIN, Symbol, Scrip string
	// Entry is the entry price in rupees, 0 = unknown. Live trades have it from the database; the bot fills
	// it in for next-open trades. EntryExact false means Entry is the latest price, an estimate made before
	// the entry session opened.
	Entry      float64
	EntryExact bool
}

// OpenTrades lists posted paper trades still waiting for their result, oldest first.
func (e *Eval) OpenTrades(ctx context.Context, model string) ([]OpenTrade, error) {
	rows, err := e.db.QueryContext(ctx, `SELECT al.signal_id, COALESCE(a.company,''), a.source, UPPER(s.direction), al.trade_ms, COALESCE(o.status,''),
 a.disseminated_ms, COALESCE(a.isin,''), COALESCE(a.symbol,''), COALESCE(a.scrip_code,'')
 FROM alerts al JOIN signals s ON s.id = al.signal_id JOIN announcements a ON a.id = s.announcement_id
 LEFT JOIN outcomes o ON o.signal_id = s.id
 WHERE al.trade_ms IS NOT NULL AND al.trade_result_ms IS NULL AND (? = '' OR s.model = ?)
 ORDER BY al.trade_ms, al.signal_id`, model, model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OpenTrade
	for rows.Next() {
		var t OpenTrade
		if err := rows.Scan(&t.SignalID, &t.Company, &t.Source, &t.Direction, &t.PostedMs, &t.Status,
			&t.FiledMs, &t.ISIN, &t.Symbol, &t.Scrip); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	live, err := e.db.QueryContext(ctx, `SELECT lt.signal_id, COALESCE(a.company,''), a.source, UPPER(lt.direction), lt.entry_ms,
 lt.entry_price, a.disseminated_ms, lt.kind, lt.entry_day, COALESCE(a.isin,''), COALESCE(a.symbol,''), COALESCE(a.scrip_code,'')
 FROM live_trades lt JOIN signals s ON s.id = lt.signal_id JOIN announcements a ON a.id = s.announcement_id
 WHERE lt.settled_ms IS NULL AND (? = '' OR s.model = ?) ORDER BY lt.entry_ms`, model, model)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return out, nil
		}
		return nil, err
	}
	defer live.Close()
	for live.Next() {
		var t OpenTrade
		var kind string
		if err := live.Scan(&t.SignalID, &t.Company, &t.Source, &t.Direction, &t.PostedMs, &t.Entry, &t.FiledMs, &kind, &t.EntryDay,
			&t.ISIN, &t.Symbol, &t.Scrip); err != nil {
			return nil, err
		}
		t.Live, t.Upstox = kind != KindNextOpen, kind == KindNextOpen
		t.EntryExact = t.Entry > 0
		out = append(out, t)
	}
	return out, live.Err()
}

// ClosedTrade is a posted paper trade whose result was sent.
type ClosedTrade struct {
	Direction string // UP or DOWN
	Traded    bool   // false: not traded (illiquid, not traded that day, no prices, ...)
	TradePct  float64
	Live      bool  // live intraday trade (D-101)
	EOD       bool  // settled on end-of-day bhavcopy prices by the evaluator (D-098, before D-104)
	SettledMs int64 // when the result was posted
}

// ClosedTrades lists posted paper trades whose result was sent, in posting order.
func (e *Eval) ClosedTrades(ctx context.Context, model string) ([]ClosedTrade, error) {
	rows, err := e.db.QueryContext(ctx, `SELECT UPPER(s.direction), o.status = 'OK' AND o.exit_reason NOT IN ('', 'no_trade'), o.trade_pct, al.trade_result_ms
 FROM alerts al JOIN signals s ON s.id = al.signal_id JOIN outcomes o ON o.signal_id = s.id
 WHERE al.trade_ms IS NOT NULL AND al.trade_result_ms IS NOT NULL AND (? = '' OR s.model = ?)
 ORDER BY al.trade_ms, al.signal_id`, model, model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ClosedTrade
	for rows.Next() {
		t := ClosedTrade{EOD: true}
		if err := rows.Scan(&t.Direction, &t.Traded, &t.TradePct, &t.SettledMs); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	live, err := e.db.QueryContext(ctx, `SELECT UPPER(lt.direction), lt.exit_reason NOT IN ('no_data', 'not_traded'), COALESCE(lt.trade_pct, 0),
 lt.kind, lt.settled_ms
 FROM live_trades lt JOIN signals s ON s.id = lt.signal_id
 WHERE lt.settled_ms IS NOT NULL AND (? = '' OR s.model = ?) ORDER BY lt.settled_ms, lt.signal_id`, model, model)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return out, nil
		}
		return nil, err
	}
	defer live.Close()
	for live.Next() {
		var t ClosedTrade
		var kind string
		if err := live.Scan(&t.Direction, &t.Traded, &t.TradePct, &kind, &t.SettledMs); err != nil {
			return nil, err
		}
		t.Live = kind != KindNextOpen
		out = append(out, t)
	}
	return out, live.Err()
}
