package store

import (
	"context"
	"testing"
	"time"

	"stonks/upstox"
)

// G2, D-107: the instrument list comes first (it replaces an outdated filing ISIN), then the filing's ISIN,
// then the bhavcopy.
func TestISINForInstruments(t *testing.T) {
	ctx := context.Background()
	db, _ := openEvalDB(t)
	s := New(db)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO prices (src, code, date, isin, open, high, low, close) VALUES ('BSE','500001','2026-12-08','INE000B01011',1,1,1,1)`); err != nil {
		t.Fatal(err)
	}
	if age, err := s.InstrumentsAge(ctx, "NSE"); err != nil || !age.IsZero() {
		t.Fatalf("empty list age %v %v", age, err)
	}
	now := time.Date(2026, 12, 10, 6, 0, 0, 0, time.UTC)
	if err := s.SaveInstruments(ctx, "NSE", []upstox.Instrument{{Code: "TECHM", ISIN: "INE669C01036", Symbol: "TECHM"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveInstruments(ctx, "BSE", []upstox.Instrument{{Code: "531825", ISIN: "INE335N01015", Symbol: "RCCEMEN"}}, now); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ isin, sym, scrip, want, why string }{
		{"INE669C01028", "TECHM", "", "INE669C01036", "list replaces an outdated filing ISIN"},
		{"", "", "531825", "INE335N01015", "BSE scrip code without a bhavcopy row"},
		{"INE111", "UNLISTED", "", "INE111", "filing ISIN when the symbol is not in the list"},
		{"", "", "500001", "INE000B01011", "bhavcopy as the last resort"},
		{"", "NOPE", "", "", "nothing found"},
	}
	for _, c := range cases {
		if got, err := s.ISINFor(ctx, c.isin, c.sym, c.scrip); err != nil || got != c.want {
			t.Errorf("%s: got %q (%v), want %q", c.why, got, err, c.want)
		}
	}

	// A refresh replaces the exchange's rows as a whole; an empty list is refused and keeps the old one.
	if err := s.SaveInstruments(ctx, "NSE", []upstox.Instrument{{Code: "INFY", ISIN: "INE009A01021"}}, now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ISINFor(ctx, "", "TECHM", ""); got != "" {
		t.Errorf("TECHM must be gone after the refresh: %q", got)
	}
	if err := s.SaveInstruments(ctx, "NSE", nil, now); err == nil {
		t.Error("empty list must be refused")
	}
	if got, _ := s.ISINFor(ctx, "", "INFY", ""); got != "INE009A01021" {
		t.Errorf("INFY after a refused refresh: %q", got)
	}
	if age, _ := s.InstrumentsAge(ctx, "NSE"); !age.Equal(now.Add(24 * time.Hour)) {
		t.Errorf("age %v", age)
	}
}
