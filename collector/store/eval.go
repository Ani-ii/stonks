package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"stonks/evaluator"
	"stonks/match"
	"stonks/prices"
)

// Eval holds the M4 tables (prices, outcomes) and their queries. It works on its
// own *sql.DB, so the collector and runner code is not touched.
type Eval struct{ db *sql.DB }

func NewEval(db *sql.DB) *Eval { return &Eval{db: db} }

const evalSchema = `
CREATE TABLE IF NOT EXISTS prices (
  src    TEXT NOT NULL,
  code   TEXT NOT NULL,
  date   TEXT NOT NULL,
  isin   TEXT NOT NULL DEFAULT '',
  open   REAL NOT NULL,
  high   REAL NOT NULL,
  low    REAL NOT NULL,
  close  REAL NOT NULL,
  volume INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (src, code, date)
);
CREATE INDEX IF NOT EXISTS idx_prices_isin ON prices (isin, date);
CREATE TABLE IF NOT EXISTS price_days (
  src        TEXT NOT NULL,
  date       TEXT NOT NULL,
  status     TEXT NOT NULL,
  rows       INTEGER NOT NULL DEFAULT 0,
  fetched_ms INTEGER NOT NULL,
  PRIMARY KEY (src, date)
);
CREATE TABLE IF NOT EXISTS outcomes (
  signal_id             INTEGER PRIMARY KEY REFERENCES signals(id),
  evaluated_ms          INTEGER NOT NULL,
  status                TEXT NOT NULL,
  bucket                TEXT NOT NULL DEFAULT '',
  entry_date            TEXT NOT NULL DEFAULT '',
  price_src             TEXT NOT NULL DEFAULT '',
  gap_pct               REAL NOT NULL DEFAULT 0,
  open_close_pct        REAL NOT NULL DEFAULT 0,
  total_pct             REAL NOT NULL DEFAULT 0,
  excess_gap_pct        REAL NOT NULL DEFAULT 0,
  excess_open_close_pct REAL NOT NULL DEFAULT 0,
  excess_total_pct      REAL NOT NULL DEFAULT 0,
  rel_volume            REAL NOT NULL DEFAULT 0,
  label                 TEXT NOT NULL DEFAULT '',
  hit                   INTEGER NOT NULL DEFAULT 0,
  exit_reason           TEXT NOT NULL DEFAULT '',
  trade_pct             REAL NOT NULL DEFAULT 0,
  pre_return_1d         REAL,
  pre_return_5d         REAL,
  pre_return_20d        REAL,
  pre_distance_20d_high REAL,
  pre_distance_20d_low  REAL,
  pre_volatility_20d    REAL
);
CREATE TABLE IF NOT EXISTS alerts (
  signal_id          INTEGER PRIMARY KEY REFERENCES signals(id),
  message_id         INTEGER NOT NULL DEFAULT 0,
  sent_ms            INTEGER NOT NULL,
  verdict_ms         INTEGER,
  verdict_message_id INTEGER
);`

func (e *Eval) EnsureSchema(ctx context.Context) error {
	if _, err := e.db.ExecContext(ctx, evalSchema); err != nil {
		return err
	}

	// Migrate databases created before the pre-move columns existed.
	columns := []string{
		"pre_return_1d",
		"pre_return_5d",
		"pre_return_20d",
		"pre_distance_20d_high",
		"pre_distance_20d_low",
		"pre_volatility_20d",
	}
	for _, column := range columns {
		rows, err := e.db.QueryContext(ctx, `PRAGMA table_info(outcomes)`)
		if err != nil {
			return err
		}
		found := false
		for rows.Next() {
			var cid, notnull, pk int
			var name, typ string
			var defaultValue sql.NullString
			if err := rows.Scan(&cid, &name, &typ, &notnull, &defaultValue, &pk); err != nil {
				rows.Close()
				return err
			}
			if name == column {
				found = true
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if !found {
			if _, err := e.db.ExecContext(ctx, `ALTER TABLE outcomes ADD COLUMN `+column+` REAL`); err != nil {
				return err
			}
		}
	}
	if err := ensureAlertColumns(ctx, e.db); err != nil {
		return err
	}
	if err := ensureLiveTrades(ctx, e.db); err != nil {
		return err
	}
	if err := ensureInstruments(ctx, e.db); err != nil {
		return err
	}
	return ensureML(ctx, e.db)
}

func (e *Eval) HasDay(ctx context.Context, src, date string) (bool, error) {
	var n int
	err := e.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM price_days WHERE src = ? AND date = ?`, src, date).Scan(&n)
	return n > 0, err
}

// DayOK reports whether the price file of src for date was downloaded and parsed. Unlike HasDay it is false for
// a day remembered as NOT_FOUND.
func (e *Eval) DayOK(ctx context.Context, src, date string) (bool, error) {
	var n int
	err := e.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM price_days WHERE src = ? AND date = ? AND status = 'OK'`, src, date).Scan(&n)
	return n > 0, err
}

func (e *Eval) SaveDay(ctx context.Context, src, date, status string, bars []prices.DayBar, now time.Time) error {
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO prices (src, code, date, isin, open, high, low, close, volume) VALUES (?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, b := range bars {
		if _, err := st.ExecContext(ctx, b.Src, b.Code, b.Date, b.ISIN, b.Open, b.High, b.Low, b.Close, b.Volume); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO price_days (src, date, status, rows, fetched_ms) VALUES (?,?,?,?,?)`,
		src, date, status, len(bars), now.UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}

func (e *Eval) bars(ctx context.Context, where string, args []any, from, to string) ([]evaluator.Bar, error) {
	rows, err := e.db.QueryContext(ctx, `SELECT date, open, high, low, close, volume FROM prices WHERE `+where+
		` AND date >= ? AND date <= ? ORDER BY date`, append(args, from, to)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []evaluator.Bar
	for rows.Next() {
		var b evaluator.Bar
		if err := rows.Scan(&b.Date, &b.Open, &b.High, &b.Low, &b.Close, &b.Volume); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (e *Eval) Bars(ctx context.Context, src, code, from, to string) ([]evaluator.Bar, error) {
	return e.bars(ctx, `src = ? AND code = ?`, []any{src, code}, from, to)
}

func (e *Eval) BarsByISIN(ctx context.Context, src, isin, from, to string) ([]evaluator.Bar, error) {
	return e.bars(ctx, `src = ? AND isin = ? AND isin <> ''`, []any{src, isin}, from, to)
}

type ScoreRow struct {
	SignalID    int64
	Model       string
	Direction   string
	Confidence  float64
	Materiality string
	Source      string
	Symbol      string
	ScripCode   string
	ISIN        string
	Company     string
	PublishedMs int64
}

func (e *Eval) ToScore(ctx context.Context, model string, redo bool) ([]ScoreRow, error) {
	flag := 0
	if redo {
		flag = 1
	}
	rows, err := e.db.QueryContext(ctx, `SELECT s.id, s.model, s.direction, s.confidence, s.materiality, a.source,
 COALESCE(a.symbol,''), COALESCE(a.scrip_code,''), COALESCE(a.isin,''), COALESCE(a.company,''), a.disseminated_ms
 FROM signals s JOIN announcements a ON a.id = s.announcement_id
 LEFT JOIN outcomes o ON o.signal_id = s.id
 WHERE (? = '' OR s.model = ?) AND (? = 1 OR o.signal_id IS NULL OR o.status = 'NO_PRICES')
 ORDER BY a.disseminated_ms, s.id`, model, model, flag)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScoreRow
	for rows.Next() {
		var r ScoreRow
		if err := rows.Scan(&r.SignalID, &r.Model, &r.Direction, &r.Confidence, &r.Materiality, &r.Source,
			&r.Symbol, &r.ScripCode, &r.ISIN, &r.Company, &r.PublishedMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (e *Eval) SaveOutcome(ctx context.Context, signalID int64, priceSrc string, r evaluator.Result, now time.Time) error {
	hit := 0
	if r.Hit {
		hit = 1
	}

	f := r.PreMove
	var r1, r5, r20, high, low, volatility any
	if f.HasReturn1D {
		r1 = f.Return1D
	}
	if f.HasReturn5D {
		r5 = f.Return5D
	}
	if f.HasReturn20D {
		r20 = f.Return20D
	}
	if f.HasDistance20DHigh {
		high = f.Distance20DHigh
	}
	if f.HasDistance20DLow {
		low = f.Distance20DLow
	}
	if f.HasVolatility20D {
		volatility = f.Volatility20D
	}

	_, err := e.db.ExecContext(ctx, `INSERT OR REPLACE INTO outcomes (
 signal_id, evaluated_ms, status, bucket, entry_date, price_src,
 gap_pct, open_close_pct, total_pct, excess_gap_pct, excess_open_close_pct,
 excess_total_pct, rel_volume, label, hit, exit_reason, trade_pct,
 pre_return_1d, pre_return_5d, pre_return_20d,
 pre_distance_20d_high, pre_distance_20d_low, pre_volatility_20d
 ) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		signalID, now.UnixMilli(), r.Status, r.Bucket, r.EntryDate, priceSrc,
		r.GapPct, r.OpenToClosePct, r.TotalPct, r.ExcessGapPct, r.ExcessOpenToClosePct, r.ExcessTotalPct, r.RelVolume,
		r.Label, hit, r.ExitReason, r.TradePct,
		r1, r5, r20, high, low, volatility)
	return err
}

// ScoredRows returns every outcome of the model with what the scorecard needs (D-082, D-083):
// signal flags, results/non-results from the stored extraction, net profit figures for the
// profit-up baseline, and a company key that is the same on both exchanges (match.NormalizeCompany).
func (e *Eval) ScoredRows(ctx context.Context, model string) ([]evaluator.ScoredRow, error) {
	rows, err := e.db.QueryContext(ctx, `SELECT s.id, COALESCE(a.company,''), a.disseminated_ms, o.entry_date, o.status,
 o.bucket, UPPER(s.direction), o.label, o.hit, o.exit_reason, o.trade_pct, COALESCE(s.flags,''), COALESCE(s.extraction_json,'')
 FROM outcomes o JOIN signals s ON s.id = o.signal_id JOIN announcements a ON a.id = s.announcement_id
 WHERE (? = '' OR s.model = ?) ORDER BY a.disseminated_ms, s.id`, model, model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []evaluator.ScoredRow
	for rows.Next() {
		var r evaluator.ScoredRow
		var company, flags, extraction string
		var hit int
		if err := rows.Scan(&r.SignalID, &company, &r.PublishedMs, &r.EntryDate, &r.Status, &r.Bucket, &r.Direction,
			&r.Label, &hit, &r.ExitReason, &r.TradePct, &flags, &extraction); err != nil {
			return nil, err
		}
		r.Hit = hit == 1
		r.CompanyKey = match.NormalizeCompany(company)
		if flags != "" {
			r.Flags = strings.Split(flags, ",")
		}
		if extraction != "" {
			var x struct {
				IsResults bool `json:"is_results"`
				NetProfit struct {
					Current *float64 `json:"current"`
					YearAgo *float64 `json:"year_ago"`
				} `json:"net_profit"`
			}
			if err := json.Unmarshal([]byte(extraction), &x); err != nil {
				return nil, fmt.Errorf("signal %d: extraction_json: %w", r.SignalID, err)
			}
			r.IsResults, r.ProfitCurrent, r.ProfitYearAgo = x.IsResults, x.NetProfit.Current, x.NetProfit.YearAgo
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// VerdictRow is an alert whose signal now has a final outcome and whose verdict was not sent yet (D-089).
type VerdictRow struct {
	SignalID       int64
	MessageID      int64  // alert's message id (0 = it was only printed)
	ChatID         string // chat the alert went to ('' = main chat, D-098)
	Company        string
	Source         string
	Direction      string // UP, DOWN, NEUTRAL
	Confidence     float64
	Status         string
	Bucket         string
	EntryDate      string
	Label          string
	Hit            bool
	GapPct         float64
	OpenToClosePct float64
	ExcessTotalPct float64
	ExitReason     string
	TradePct       float64
}

// PendingVerdicts lists alerts whose outcome is final (anything but NO_PRICES, which is retried) and
// whose verdict has not been sent, oldest alert first.
func (e *Eval) PendingVerdicts(ctx context.Context, model string) ([]VerdictRow, error) {
	return e.pendingAlerts(ctx, `al.message_id, al.chat_id`, `al.verdict_ms IS NULL`, `al.sent_ms, al.signal_id`, model)
}

// pendingAlerts lists alerted signals with a final outcome that match where; msgCols picks which message
// (alert or paper-trade entry) and chat the reply goes under.
func (e *Eval) pendingAlerts(ctx context.Context, msgCols, where, order, model string) ([]VerdictRow, error) {
	rows, err := e.db.QueryContext(ctx, `SELECT al.signal_id, `+msgCols+`, COALESCE(a.company,''), a.source, UPPER(s.direction), s.confidence,
 o.status, o.bucket, o.entry_date, o.label, o.hit, o.gap_pct, o.open_close_pct, o.excess_total_pct, o.exit_reason, o.trade_pct
 FROM alerts al JOIN signals s ON s.id = al.signal_id JOIN announcements a ON a.id = s.announcement_id
 JOIN outcomes o ON o.signal_id = s.id
 WHERE `+where+` AND o.status <> 'NO_PRICES' AND (? = '' OR s.model = ?)
 ORDER BY `+order, model, model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VerdictRow
	for rows.Next() {
		var v VerdictRow
		var hit int
		if err := rows.Scan(&v.SignalID, &v.MessageID, &v.ChatID, &v.Company, &v.Source, &v.Direction, &v.Confidence, &v.Status, &v.Bucket,
			&v.EntryDate, &v.Label, &hit, &v.GapPct, &v.OpenToClosePct, &v.ExcessTotalPct, &v.ExitReason, &v.TradePct); err != nil {
			return nil, err
		}
		v.Hit = hit == 1
		out = append(out, v)
	}
	return out, rows.Err()
}

// MarkVerdict records that the verdict for an alert was sent.
func (e *Eval) MarkVerdict(ctx context.Context, signalID, messageID int64, now time.Time) error {
	_, err := e.db.ExecContext(ctx, `UPDATE alerts SET verdict_ms = ?, verdict_message_id = ? WHERE signal_id = ?`,
		now.UnixMilli(), messageID, signalID)
	return err
}

// DigestSignal is one signal created inside the digest window.
type DigestSignal struct {
	Company     string
	Source      string
	Direction   string
	Confidence  float64
	Materiality string
	Alerted     bool
}

// DigestSignals lists the model's signals created at or after fromMs, oldest first.
func (e *Eval) DigestSignals(ctx context.Context, model string, fromMs int64) ([]DigestSignal, error) {
	rows, err := e.db.QueryContext(ctx, `SELECT COALESCE(a.company,''), a.source, UPPER(s.direction), s.confidence, s.materiality,
 s.notified_ms IS NOT NULL
 FROM signals s JOIN announcements a ON a.id = s.announcement_id
 WHERE s.created_ms >= ? AND (? = '' OR s.model = ?) ORDER BY s.created_ms, s.id`, fromMs, model, model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DigestSignal
	for rows.Next() {
		var d DigestSignal
		if err := rows.Scan(&d.Company, &d.Source, &d.Direction, &d.Confidence, &d.Materiality, &d.Alerted); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ScoredSince counts the model's OK outcomes evaluated at or after fromMs and how many of them were hits.
func (e *Eval) ScoredSince(ctx context.Context, model string, fromMs int64) (n, hits int, err error) {
	var h sql.NullInt64
	err = e.db.QueryRowContext(ctx, `SELECT COUNT(*), SUM(o.hit) FROM outcomes o JOIN signals s ON s.id = o.signal_id
 WHERE o.status = 'OK' AND o.evaluated_ms >= ? AND (? = '' OR s.model = ?)`, fromMs, model, model).Scan(&n, &h)
	return n, int(h.Int64), err
}
