package evaluator

import (
	"fmt"
	"strings"
	"testing"
)

// bars26 builds 26 consecutive daily bars ending 2026-11-27, close rising 1 per day from 100.
func bars26() []Bar {
	var out []Bar
	for i := 0; i < 26; i++ {
		c := 100 + float64(i)
		out = append(out, Bar{Date: fmt.Sprintf("2026-11-%02d", i+2), Open: c, High: c + 1, Low: c - 1, Close: c, Volume: 100})
	}
	return out
}

func TestPreMoveAtUsesOnlyBarsClosedBeforePublication(t *testing.T) {
	bars := bars26() // last bar 2026-11-27, close 125; previous 124

	// After the close on the 27th: the 27th's bar is complete and included.
	f, asOf := PreMoveAt(bars, at(2026, 11, 27, 18, 0))
	if asOf != "2026-11-27" || !f.HasReturn1D || !near(f.Return1D, pct(125, 124)) {
		t.Fatalf("after close: asOf %s %+v", asOf, f)
	}
	// During market hours on the 27th: that bar is not finished, so it stops at the 26th.
	f, asOf = PreMoveAt(bars, at(2026, 11, 27, 11, 0))
	if asOf != "2026-11-26" || !near(f.Return1D, pct(124, 123)) {
		t.Fatalf("market hours: asOf %s %+v", asOf, f)
	}
	// Pre-open on the 27th: same as market hours.
	if _, asOf = PreMoveAt(bars, at(2026, 11, 27, 8, 30)); asOf != "2026-11-26" {
		t.Fatalf("pre-open: asOf %s", asOf)
	}
	// Order of input does not matter.
	rev := make([]Bar, len(bars))
	for i := range bars {
		rev[len(bars)-1-i] = bars[i]
	}
	if _, asOf = PreMoveAt(rev, at(2026, 11, 27, 18, 0)); asOf != "2026-11-27" {
		t.Fatalf("reversed: asOf %s", asOf)
	}
	// Nothing before the filing.
	if f, asOf = PreMoveAt(bars, at(2026, 11, 1, 18, 0)); asOf != "" || f.HasReturn1D {
		t.Fatalf("no history: asOf %q %+v", asOf, f)
	}
}

func TestPreMoveSummary(t *testing.T) {
	f, _ := PreMoveAt(bars26(), at(2026, 11, 27, 18, 0))
	s := f.Summary()
	for _, want := range []string{"1d +0.8%", "5d +4.2%", "20d +19.0%", "0.8% below 20d high", "above 20d low", "daily vol"} {
		if !strings.Contains(s, want) {
			t.Fatalf("summary %q lacks %q", s, want)
		}
	}
	if (PreMove{}).Summary() != "" {
		t.Fatal("empty features should give an empty summary")
	}
	edge := PreMove{Distance20DHigh: -0.01, HasDistance20DHigh: true, Distance20DLow: 0.02, HasDistance20DLow: true}
	if got := edge.Summary(); got != "at 20d high, at 20d low" {
		t.Fatalf("edge summary %q", got)
	}
	short := PreMove{Return1D: -2.04, HasReturn1D: true}
	if got := short.Summary(); got != "1d -2.0%" {
		t.Fatalf("short summary %q", got)
	}
}

func TestPlain(t *testing.T) {
	f := PreMove{Return1D: 0.8, Return5D: 6.2, Return20D: 11, Distance20DHigh: -1.5, Distance20DLow: 9.8, Volatility20D: 2.1,
		HasReturn1D: true, HasReturn5D: true, HasReturn20D: true, HasDistance20DHigh: true, HasDistance20DLow: true, HasVolatility20D: true}
	got := strings.Join(f.Plain(), "\n")
	want := "1 day +0.8% · 1 week +6.2% · 1 month +11.0%\n1.5% below its 1-month high\nNormal daily swing ±2.1%"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	low := PreMove{Distance20DHigh: -12, Distance20DLow: 0.01, HasDistance20DHigh: true, HasDistance20DLow: true}
	if got := low.Plain(); len(got) != 1 || got[0] != "At its 1-month low" {
		t.Fatalf("near low: %q", got)
	}
	if (PreMove{}).Plain() != nil {
		t.Fatal("empty features must give nil")
	}
}
