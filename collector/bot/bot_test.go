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
		"Not traded: 1 · Open: 2", "All scored UP/DOWN signals (all time)\nnone yet", "anecdotes"} {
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
