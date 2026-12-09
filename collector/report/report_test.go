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

func TestPaperTradeMessages(t *testing.T) {
	filed := time.Date(2026, 12, 3, 18, 12, 0, 0, time.FixedZone("IST", 5*3600+1800))
	in := FormatTradeEntry("Acme Ltd", "NSE", "down", filed, evaluator.DefaultConfig())
	has(t, in, "📝 PAPER TRADE · SHORT Acme Ltd (NSE)\nEnter at the next market open (filed 03 Dec 18:12 IST)\n",
		"Target −2.5% · Stop-loss +1.5% · otherwise exit at that day's close\n", "Costs 0.3% round trip.")
	won := FormatTradeResult(store.VerdictRow{Company: "Acme Ltd", Source: "NSE", Direction: "UP", Status: "OK", EntryDate: "2026-12-04", ExitReason: "target", TradePct: 2.2})
	has(t, won, "✅ WIN · BUY Acme Ltd (NSE)\nBUY on 04 Dec: hit the profit target → +2.2% after costs")
	lost := FormatTradeResult(store.VerdictRow{Company: "B", Source: "BSE", Direction: "DOWN", Status: "OK", EntryDate: "2026-12-04", ExitReason: "close", TradePct: -0.9})
	has(t, lost, "❌ LOSS · SHORT B (BSE)", "held to the close → -0.9% after costs")
	none := FormatTradeResult(store.VerdictRow{Company: "C", Source: "NSE", Direction: "UP", Status: "ILLIQUID"})
	has(t, none, "⚪ NOT TRADED · BUY C (NSE)\nToo little trading")
}

// D-104: the digest and /stats count the posted paper trades as settled, not the scorecard's daily-bar trades.
func TestTradeRecordInDigestAndStats(t *testing.T) {
	day := time.Date(2026, 12, 10, 23, 55, 0, 0, time.UTC)
	recent, old := day.Add(-2*time.Hour).UnixMilli(), day.Add(-72*time.Hour).UnixMilli()
	trades := []store.ClosedTrade{
		{Direction: "UP", Traded: true, TradePct: 2.2, SettledMs: recent},
		{Direction: "DOWN", Traded: true, TradePct: -1.8, SettledMs: recent, Live: true},
		{Direction: "UP", Traded: true, TradePct: 1.0, SettledMs: old, EOD: true},
		{Direction: "UP", SettledMs: recent}, // not traded
	}
	card := evaluator.BuildCard([]evaluator.ScoredRow{
		{SignalID: 1, CompanyKey: "a", EntryDate: "2026-11-30", Status: "OK", Bucket: "after_close", Direction: "UP", Label: "UP", Hit: true, ExitReason: "target", TradePct: 9},
	})
	out := FormatDigest(Digest{Day: day, Model: "m", Card: card, Trades: trades})
	has(t, out, "Paper trades (as posted and settled)", "Settled in 24 h: 2, won 50%, avg +0.2% after costs",
		"All time: 3, won 67%, avg +0.5% after costs", "🟢 BUY 2, won 100%, avg +1.6% · 🔴 SHORT 1, won 0%, avg -1.8%",
		"incl. 1 settled on end-of-day prices (before D-104)", "Called right: 100% of 1")
	if strings.Contains(out, "+9.0") || strings.Contains(out, "+9%") {
		t.Errorf("scorecard trades must not appear in the digest:\n%s", out)
	}
	stats := FormatTradeStats(trades, 1, card)
	has(t, stats, "Closed 3 · won 2 (67%) · avg +0.5% after costs", "⚡ live intraday 1, won 0%, avg -1.8%",
		"settled on end-of-day prices (before D-104) 1, won 100%, avg +1.0%", "Not traded: 1 · Open: 1",
		"Calls checked against the market (all time)\nright 100% of 1 (always UP would get 100%)")
	none := FormatDigest(Digest{Day: day, Model: "m", Card: evaluator.BuildCard(nil), Trades: trades[3:]})
	has(t, none, "none closed yet (not traded: 1)")
}
