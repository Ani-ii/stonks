package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Training data for a later model (D-105, D-056): one row per signal, every direction, alerted or not.
// features_json is what was known when the signal was made (dataset.Features); the label columns are
// filled after its session from Upstox 5-minute candles: a long and a short paper trade with the same
// target, stop and costs as the posted trades, the raw move to the close, and Nifty 50 over the same span.
const mlSchema = `
CREATE TABLE IF NOT EXISTS ml_rows (
  signal_id       INTEGER PRIMARY KEY REFERENCES signals(id),
  feature_version INTEGER NOT NULL,
  features_json   TEXT NOT NULL,
  snapshot_ms     INTEGER NOT NULL,
  backfilled      INTEGER NOT NULL DEFAULT 0, -- 1 = features rebuilt later from stored data (no live quote)
  label_status    TEXT NOT NULL DEFAULT 'pending', -- pending | ok | not_traded | no_data | no_upstox
  instrument_key  TEXT NOT NULL DEFAULT '',
  session_day     TEXT NOT NULL DEFAULT '',   -- YYYY-MM-DD (IST) of the labelled session
  entry_price     REAL,                       -- open of the first 5-min candle at or after the entry time
  entry_ms        INTEGER,
  long_exit       TEXT NOT NULL DEFAULT '',   -- target | stop | ambiguous | close
  long_pct        REAL,                       -- after costs
  short_exit      TEXT NOT NULL DEFAULT '',
  short_pct       REAL,
  close_pct       REAL,                       -- entry to the session's last trade, raw, no costs
  nifty_pct       REAL,                       -- Nifty 50 over the same span
  labelled_ms     INTEGER
);
CREATE INDEX IF NOT EXISTS idx_ml_status ON ml_rows (label_status);`

// Label statuses in ml_rows.
const (
	LabelPending   = "pending"
	LabelOK        = "ok"
	LabelNotTraded = "not_traded"
	LabelNoData    = "no_data"
	LabelNoUpstox  = "no_upstox"
)

func ensureML(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, mlSchema)
	return err
}

// SaveFeatures stores a signal's feature snapshot once; a second call for the same signal does nothing.
func (s *SQLite) SaveFeatures(ctx context.Context, signalID int64, version int, featuresJSON string, backfilled bool, now time.Time) error {
	bf := 0
	if backfilled {
		bf = 1
	}
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO ml_rows (signal_id, feature_version, features_json, snapshot_ms, backfilled)
 VALUES (?,?,?,?,?)`, signalID, version, featuresJSON, now.UnixMilli(), bf)
	return err
}

// MLPending is a row still waiting for its label.
type MLPending struct {
	SignalID  int64
	CreatedMs int64 // signal time: the earliest moment we could have acted
	ISIN      string
	Symbol    string
	Scrip     string
}

// PendingLabels lists unlabelled rows, oldest signal first.
func (s *SQLite) PendingLabels(ctx context.Context, limit int) ([]MLPending, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.signal_id, sg.created_ms, COALESCE(a.isin,''), COALESCE(a.symbol,''), COALESCE(a.scrip_code,'')
 FROM ml_rows m JOIN signals sg ON sg.id = m.signal_id JOIN announcements a ON a.id = sg.announcement_id
 WHERE m.label_status = 'pending' ORDER BY sg.created_ms, m.signal_id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MLPending
	for rows.Next() {
		var p MLPending
		if err := rows.Scan(&p.SignalID, &p.CreatedMs, &p.ISIN, &p.Symbol, &p.Scrip); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// MLLabel is the outcome of one row. Prices and returns are stored only when Status is LabelOK.
type MLLabel struct {
	Status        string
	InstrumentKey string
	SessionDay    string
	Entry         float64
	EntryMs       int64
	LongExit      string
	LongPct       float64
	ShortExit     string
	ShortPct      float64
	ClosePct      float64
	NiftyPct      *float64 // nil when the index candles did not cover the entry
}

// SaveLabel stores a final label.
func (s *SQLite) SaveLabel(ctx context.Context, signalID int64, l MLLabel, now time.Time) error {
	var entry, ems, lp, sp, cp, np any
	if l.Status == LabelOK {
		entry, ems, lp, sp, cp = l.Entry, l.EntryMs, l.LongPct, l.ShortPct, l.ClosePct
		if l.NiftyPct != nil {
			np = *l.NiftyPct
		}
	}
	_, err := s.db.ExecContext(ctx, `UPDATE ml_rows SET label_status = ?, instrument_key = ?, session_day = ?, entry_price = ?, entry_ms = ?,
 long_exit = ?, long_pct = ?, short_exit = ?, short_pct = ?, close_pct = ?, nifty_pct = ?, labelled_ms = ? WHERE signal_id = ?`,
		l.Status, l.InstrumentKey, l.SessionDay, entry, ems, l.LongExit, lp, l.ShortExit, sp, cp, np, now.UnixMilli(), signalID)
	return err
}

// Unsnapshotted is a stored signal without an ml_rows row, with what dataset.Build needs.
type Unsnapshotted struct {
	Row            Row
	SignalID       int64
	Model          string
	Direction      string
	Confidence     float64
	Materiality    string
	Flags          string
	ModelDirection string
	TextChars      int
	ExtractionJSON string
	CreatedMs      int64
	Alerted        bool
}

// Unsnapshotted lists signals that have no ml_rows row yet, oldest first (for the backfill).
func (s *SQLite) Unsnapshotted(ctx context.Context, limit int) ([]Unsnapshotted, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+annCols+`, sg.id, sg.model, sg.direction, sg.confidence, sg.materiality,
 sg.flags, sg.model_direction, sg.text_chars, COALESCE(sg.extraction_json,''), sg.created_ms, sg.notified_ms IS NOT NULL
 FROM signals sg JOIN announcements a ON a.id = sg.announcement_id
 LEFT JOIN ml_rows m ON m.signal_id = sg.id
 WHERE m.signal_id IS NULL ORDER BY sg.created_ms, sg.id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Unsnapshotted
	for rows.Next() {
		var u Unsnapshotted
		var sub, dis, seen int64
		var bl int
		a := &u.Row.A
		if err := rows.Scan(&u.Row.ID, &a.Source, &a.SourceID, &a.Symbol, &a.ScripCode, &a.ISIN, &a.Company, &a.Category,
			&a.Subcategory, &a.Headline, &a.Subject, &a.AttachmentURL, &a.AttachmentName, &sub, &dis, &seen, &bl,
			&u.SignalID, &u.Model, &u.Direction, &u.Confidence, &u.Materiality, &u.Flags, &u.ModelDirection, &u.TextChars,
			&u.ExtractionJSON, &u.CreatedMs, &u.Alerted); err != nil {
			return nil, err
		}
		fillTimes(&u.Row, sub, dis, seen, bl)
		out = append(out, u)
	}
	return out, rows.Err()
}

// MLExportRow is one row of the training file.
type MLExportRow struct {
	SignalID     int64
	CreatedMs    int64
	FeaturesJSON string
	Backfilled   bool
	Status       string
	SessionDay   string
	Entry        sql.NullFloat64
	LongExit     string
	LongPct      sql.NullFloat64
	ShortExit    string
	ShortPct     sql.NullFloat64
	ClosePct     sql.NullFloat64
	NiftyPct     sql.NullFloat64
}

// MLExport returns every row in signal order.
func (s *SQLite) MLExport(ctx context.Context) ([]MLExportRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.signal_id, sg.created_ms, m.features_json, m.backfilled, m.label_status, m.session_day,
 m.entry_price, m.long_exit, m.long_pct, m.short_exit, m.short_pct, m.close_pct, m.nifty_pct
 FROM ml_rows m JOIN signals sg ON sg.id = m.signal_id ORDER BY sg.created_ms, m.signal_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MLExportRow
	for rows.Next() {
		var r MLExportRow
		var bf int
		if err := rows.Scan(&r.SignalID, &r.CreatedMs, &r.FeaturesJSON, &bf, &r.Status, &r.SessionDay, &r.Entry,
			&r.LongExit, &r.LongPct, &r.ShortExit, &r.ShortPct, &r.ClosePct, &r.NiftyPct); err != nil {
			return nil, err
		}
		r.Backfilled = bf == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

// MLFeatureRow is a stored feature row with what is needed to look up its stock's prices.
type MLFeatureRow struct {
	SignalID      int64
	FeaturesJSON  string
	Source        string
	Symbol        string
	ScripCode     string
	ISIN          string
	Company       string
	DisseminateMs int64
}

// MLFeatureRows returns every row in signal order.
func (s *SQLite) MLFeatureRows(ctx context.Context) ([]MLFeatureRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.signal_id, m.features_json, a.source, COALESCE(a.symbol,''), COALESCE(a.scrip_code,''),
 COALESCE(a.isin,''), COALESCE(a.company,''), a.disseminated_ms
 FROM ml_rows m JOIN signals sg ON sg.id = m.signal_id JOIN announcements a ON a.id = sg.announcement_id ORDER BY m.signal_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MLFeatureRow
	for rows.Next() {
		var r MLFeatureRow
		if err := rows.Scan(&r.SignalID, &r.FeaturesJSON, &r.Source, &r.Symbol, &r.ScripCode, &r.ISIN, &r.Company, &r.DisseminateMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateFeatures replaces the stored features of a row (D-111); the label is not touched.
func (s *SQLite) UpdateFeatures(ctx context.Context, signalID int64, featuresJSON string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE ml_rows SET features_json = ? WHERE signal_id = ?`, featuresJSON, signalID)
	return err
}

// MLCounts counts rows by label status.
func (s *SQLite) MLCounts(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT label_status, COUNT(*) FROM ml_rows GROUP BY label_status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}

// LabelledOn lists the rows with an ok label for this session (YYYY-MM-DD), for a relabel after a fix (D-114).
func (s *SQLite) LabelledOn(ctx context.Context, day string) ([]MLLabelled, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.signal_id, sg.created_ms, COALESCE(a.isin,''), COALESCE(a.symbol,''), COALESCE(a.scrip_code,''),
 m.instrument_key, m.session_day, m.entry_price, m.entry_ms, m.long_exit, m.long_pct, m.short_exit, m.short_pct, m.close_pct, m.nifty_pct
 FROM ml_rows m JOIN signals sg ON sg.id = m.signal_id JOIN announcements a ON a.id = sg.announcement_id
 WHERE m.label_status = 'ok' AND m.session_day = ? ORDER BY m.signal_id`, day)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MLLabelled
	for rows.Next() {
		r := MLLabelled{Label: MLLabel{Status: LabelOK}}
		p, l := &r.Row, &r.Label
		if err := rows.Scan(&p.SignalID, &p.CreatedMs, &p.ISIN, &p.Symbol, &p.Scrip, &l.InstrumentKey, &l.SessionDay, &l.Entry, &l.EntryMs,
			&l.LongExit, &l.LongPct, &l.ShortExit, &l.ShortPct, &l.ClosePct, &l.NiftyPct); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MLLabelled is a labelled row with what is needed to label it again.
type MLLabelled struct {
	Row   MLPending
	Label MLLabel
}

// OfficialClose is the close in the exchange's daily price file (src NSE or BSE); 0 = no such row stored.
func (s *SQLite) OfficialClose(ctx context.Context, src, isin, day string) (float64, error) {
	var c float64
	err := s.db.QueryRowContext(ctx, `SELECT close FROM prices WHERE src = ? AND isin = ? AND date = ? ORDER BY volume DESC LIMIT 1`, src, isin, day).Scan(&c)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return c, err
}

// RetryLabels puts rows with this final status back to pending (e.g. no_upstox after the instrument list
// found more ISINs, D-107). Returns how many.
func (s *SQLite) RetryLabels(ctx context.Context, status string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE ml_rows SET label_status = 'pending', instrument_key = '', labelled_ms = NULL
 WHERE label_status = ?`, status)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
