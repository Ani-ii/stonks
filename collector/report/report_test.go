package report

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"stonks/evaluator"
	"stonks/store"
)

func has(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Fatalf("%q lacks %q", s, p)
		}
	}
}

func TestFormatVerdict(t *testing.T) {
	hit := store.VerdictRow{Company: "PG Electroplast Limited", Source: "NSE", Direction: "UP", Confidence: 0.8, Status: "OK",
		EntryDate: "2026-10-28", Label: "UP", Hit: true, GapPct: 1.89, OpenToClosePct: 5.18, ExcessTotalPct: 7.39, ExitReason: "target", TradePct: 2.2}
	has(t, FormatVerdict(hit), "✅ RIGHT · PG Electroplast Limited (NSE)\n", "We said UP (80% confident). On 28 Oct it beat Nifty 50 by 7.4% → 🟢 UP",
		"Opened +1.9%, then +5.2% from open to close", "Paper trade: hit its profit target → +2.2% after costs")

	miss := hit
	miss.Hit, miss.Label, miss.ExcessTotalPct, miss.ExitReason, miss.TradePct = false, "DOWN", -7.71, "stop", -1.8
	has(t, FormatVerdict(miss), "❌ WRONG", "trailed Nifty 50 by 7.7% → 🔴 DOWN", "hit its stop-loss → -1.8%")

	flat := hit
	flat.Label, flat.ExcessTotalPct = "NEUTRAL", 0.42
	has(t, FormatVerdict(flat), "moved in line with Nifty 50 (+0.4%) → ⚪ NEUTRAL")

	neutral := hit
	neutral.Direction, neutral.ExitReason = "NEUTRAL", "no_trade"
	if strings.Contains(FormatVerdict(neutral), "Paper trade") {
		t.Fatal("no_trade must not print a trade line")
	}

	ill := store.VerdictRow{Company: "Ashish Polyplast", Source: "BSE", Direction: "UP", Confidence: 0.7, Status: "ILLIQUID"}
	has(t, FormatVerdict(ill), "⚪ NOT SCORED · Ashish Polyplast (BSE)\nWe said UP (70% confident). Too little trading")
	odd := store.VerdictRow{Company: "X", Source: "BSE", Direction: "UP", Status: "SOMETHING_NEW"}
	has(t, FormatVerdict(odd), "Not scored: SOMETHING_NEW")
}

func TestFormatDigest(t *testing.T) {
	var sigs []store.DigestSignal
	for i := 0; i < 18; i++ {
		sigs = append(sigs, store.DigestSignal{Company: fmt.Sprintf("Co%d Ltd", i), Source: "BSE", Direction: "UP", Confidence: 0.8, Materiality: "high", Alerted: true})
	}
	sigs = append(sigs, store.DigestSignal{Company: "Quiet Ltd", Source: "NSE", Direction: "NEUTRAL", Confidence: 0.3, Materiality: "low"})
	card := evaluator.BuildCard([]evaluator.ScoredRow{
		{SignalID: 1, CompanyKey: "a", EntryDate: "2026-11-30", Status: "OK", Bucket: "after_close", Direction: "UP", Label: "UP", Hit: true, IsResults: true},
		{SignalID: 2, CompanyKey: "b", EntryDate: "2026-11-30", Status: "OK", Bucket: "after_close", Direction: "UP", Label: "DOWN"},
	})
	d := Digest{Day: time.Date(2026, 11, 30, 23, 45, 0, 0, time.UTC), Model: "gemini:gemini-3.5-flash-lite", Signals: sigs, ScoredN: 2, ScoredHits: 1, Card: card}
	out := FormatDigest(d)
	has(t, out, "📊 Daily digest · Tue 01 Dec 2026", "Last 24 h: 19 signals (🟢 18 · 🔴 0 · ⚪ 1), 18 alerts",
		"🟢 UP Co0 Ltd (BSE) 80% · high", "… and 3 more", "Scored in 24 h: 2, called right 50%",
		"Called right: 50% of 2 (guessing \"always UP\" would get 50%)", "Results filings: right 100% of 1", "Non-results filings: right 0% of 1",
		"anecdotes", "not investment advice")
	if strings.Contains(out, "Quiet Ltd") || strings.Contains(out, "Co15 Ltd") {
		t.Fatalf("only the first 15 alerts are listed, never non-alerted signals:\n%s", out)
	}
	empty := FormatDigest(Digest{Day: d.Day, Model: "m", Card: evaluator.BuildCard(nil)})
	has(t, empty, "Last 24 h: 0 signals", "Scored in 24 h: 0, called right n/a", "nothing scored yet")
}
