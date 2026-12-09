package bot

import (
	"context"
	"strings"
	"testing"
	"time"

	"stonks/evaluator"
	"stonks/store"
)

type fakeSrc struct {
	open   []store.OpenTrade
	closed []store.ClosedTrade
}

func (f fakeSrc) OpenTrades(context.Context, string) ([]store.OpenTrade, error) { return f.open, nil }
func (f fakeSrc) ClosedTrades(context.Context, string) ([]store.ClosedTrade, error) {
	return f.closed, nil
}
func (f fakeSrc) ScoredRows(context.Context, string) ([]evaluator.ScoredRow, error) { return nil, nil }

func TestParse(t *testing.T) {
	b := &Bot{Username: "StonksBot"}
	for in, want := range map[string]string{
		"/open": "open", "/open@stonksbot": "open", "/STATS@StonksBot extra": "stats",
		"/open@OtherBot": "", "hello /open": "", "": "", "/": "",
	} {
		if got := b.Parse(in); got != want {
			t.Errorf("Parse(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAnswers(t *testing.T) {
	ctx := context.Background()
	posted := time.Date(2026, 12, 4, 18, 30, 0, 0, time.FixedZone("IST", 5*3600+1800)).UnixMilli()
	b := &Bot{Src: fakeSrc{
		open: []store.OpenTrade{{Company: "Acme Ltd", Source: "NSE", Direction: "UP", PostedMs: posted},
			{Company: "Beta Ltd", Source: "BSE", Direction: "DOWN", PostedMs: posted, Status: "NO_PRICES"}},
		closed: []store.ClosedTrade{{Direction: "UP", Traded: true, TradePct: 2.2}, {Direction: "UP", Traded: true, TradePct: -1.8},
			{Direction: "DOWN", Traded: true, TradePct: 0.5}, {Direction: "UP"}},
	}}
	open, ok, err := b.Answer(ctx, "open")
	if err != nil || !ok || !strings.Contains(open, "📂 Open paper trades: 2\n• 🟢 BUY Acme Ltd (NSE) · posted 04 Dec 18:30 · result after the evening scoring run\n• 🔴 SHORT Beta Ltd (BSE)") ||
		!strings.Contains(open, "waiting for price files") {
		t.Fatalf("/open:\n%s (%v)", open, err)
	}
	stats, _, _ := b.Answer(ctx, "stats")
	for _, want := range []string{"Closed 3 · won 2 (67%) · avg +0.3% after costs", "🟢 BUY 2, won 50%, avg +0.2% · 🔴 SHORT 1, won 100%, avg +0.5%",
		"Not traded: 1 · Open: 2", "Calls checked against the market (all time)\nnone scored yet", "anecdotes"} {
		if !strings.Contains(stats, want) {
			t.Errorf("/stats missing %q:\n%s", want, stats)
		}
	}
	if help, ok, _ := b.Answer(ctx, "whatever"); !ok || !strings.Contains(help, "/open · ") {
		t.Errorf("unknown command must get help:\n%s", help)
	}
	if empty, _, _ := (&Bot{Src: fakeSrc{}}).Answer(ctx, "open"); !strings.HasPrefix(empty, "📂 No open paper trades.") {
		t.Errorf("empty /open: %s", empty)
	}
}

// /open shows entry, target and stop-loss in rupees: exact for live trades and opened next-open trades,
// marked ≈ when only the latest price is known.
func TestOpenShowsPrices(t *testing.T) {
	posted := time.Date(2026, 12, 4, 18, 30, 0, 0, time.FixedZone("IST", 5*3600+1800)).UnixMilli()
	b := &Bot{Src: fakeSrc{open: []store.OpenTrade{
		{Company: "Acme Ltd", Source: "NSE", Direction: "UP", PostedMs: posted, ISIN: "A"},
		{Company: "Beta Ltd", Source: "BSE", Direction: "DOWN", PostedMs: posted, ISIN: "B"},
		{Company: "Live Ltd", Source: "NSE", Direction: "UP", PostedMs: posted, Live: true, Entry: 1000, EntryExact: true},
		{Company: "Gone Ltd", Source: "NSE", Direction: "UP", PostedMs: posted, ISIN: "C"},
	}}}
	b.Entry = func(_ context.Context, t store.OpenTrade) (float64, bool, error) {
		switch t.ISIN {
		case "A":
			return 200, true, nil
		case "B":
			return 100, false, nil
		}
		return 0, false, nil // no price: no line
	}
	open, _, _ := b.Answer(context.Background(), "open")
	for _, want := range []string{
		"Acme Ltd (NSE) · posted 04 Dec 18:30 · result after the evening scoring run\n   Entry ₹200.00 · Target ₹205.00 · Stop ₹197.00",
		"Beta Ltd (BSE)", "   Entry at the open (now ₹100.00) · Target ≈ ₹97.50 · Stop ≈ ₹101.50",
		"Live Ltd (NSE) · posted 04 Dec 18:30 · ⚡ live, exits by today's close\n   Entry ₹1000.0 · Target ₹1025.0 · Stop ₹985.00",
	} {
		if !strings.Contains(open, want) {
			t.Errorf("/open missing %q:\n%s", want, open)
		}
	}
	if strings.Contains(open, "Gone Ltd (NSE) · posted 04 Dec 18:30 · result after the evening scoring run\n   Entry") {
		t.Errorf("trade without a price got a price line:\n%s", open)
	}
}
