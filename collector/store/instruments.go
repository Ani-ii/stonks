package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"stonks/upstox"
)

// The Upstox instrument list (G2, D-107): NSE symbol / BSE scrip code -> current ISIN, for ISINFor. The
// runner refreshes it daily from Upstox's public file; one exchange is replaced as a whole in a transaction.
const instrumentsSchema = `
CREATE TABLE IF NOT EXISTS instruments (
  exchange   TEXT NOT NULL,  -- NSE | BSE
  code       TEXT NOT NULL,  -- NSE trading symbol | BSE scrip code
  isin       TEXT NOT NULL,
  symbol     TEXT NOT NULL DEFAULT '',
  name       TEXT NOT NULL DEFAULT '',
  updated_ms INTEGER NOT NULL,
  PRIMARY KEY (exchange, code)
);`

func ensureInstruments(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, instrumentsSchema)
	return err
}

// SaveInstruments replaces the stored list of one exchange. An empty list is refused (keeps the old one).
func (s *SQLite) SaveInstruments(ctx context.Context, exchange string, list []upstox.Instrument, now time.Time) error {
	if len(list) == 0 {
		return fmt.Errorf("instruments %s: empty list, not replaced", exchange)
	}
	if err := ensureInstruments(ctx, s.db); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM instruments WHERE exchange = ?`, exchange); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO instruments (exchange, code, isin, symbol, name, updated_ms) VALUES (?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	ms := now.UnixMilli()
	for _, in := range list {
		if _, err := stmt.ExecContext(ctx, exchange, in.Code, in.ISIN, in.Symbol, in.Name, ms); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// InstrumentsAge is when the list of an exchange was last refreshed (zero = never).
func (s *SQLite) InstrumentsAge(ctx context.Context, exchange string) (time.Time, error) {
	if err := ensureInstruments(ctx, s.db); err != nil {
		return time.Time{}, err
	}
	var ms sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(updated_ms) FROM instruments WHERE exchange = ?`, exchange).Scan(&ms); err != nil {
		return time.Time{}, err
	}
	if !ms.Valid {
		return time.Time{}, nil
	}
	return time.UnixMilli(ms.Int64), nil
}
