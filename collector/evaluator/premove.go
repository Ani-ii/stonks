package evaluator

import (
	"fmt"
	"strings"
	"time"
)

// PreMoveAt computes the pre-move features as they were known when the filing was published (D-084):
// only daily bars completed before publication are used, i.e. bars dated before the filing day, plus the
// filing day's own bar when the filing came at or after the 15:30 IST close. It returns the features and the
// date of the last bar used ("" when there is none), so a reader can see how fresh the prices are.
func PreMoveAt(bars []Bar, published time.Time) (PreMove, string) {
	bars = sorted(bars)
	day := published.In(ist).Format("2006-01-02")
	closed := minutesIST(published) >= 15*60+30
	end := -1
	for i, b := range bars {
		if b.Date < day || (b.Date == day && closed) {
			end = i
		}
	}
	if end < 0 {
		return PreMove{}, ""
	}
	return calculatePreMove(bars, end), bars[end].Date
}

// Summary is a one-line, human-readable version, e.g.
// "1d +0.8%, 5d +6.2%, 20d +11.0% · 1.5% below 20d high, 9.8% above 20d low · daily vol 2.1%".
// Returns "" when no feature is available.
func (f PreMove) Summary() string {
	var moves []string
	if f.HasReturn1D {
		moves = append(moves, fmt.Sprintf("1d %+.1f%%", f.Return1D))
	}
	if f.HasReturn5D {
		moves = append(moves, fmt.Sprintf("5d %+.1f%%", f.Return5D))
	}
	if f.HasReturn20D {
		moves = append(moves, fmt.Sprintf("20d %+.1f%%", f.Return20D))
	}
	var parts []string
	if len(moves) > 0 {
		parts = append(parts, strings.Join(moves, ", "))
	}
	var rng []string
	// Within 0.05% rounds to 0.0%, so say "at" instead of printing "0.0% below".
	if f.HasDistance20DHigh {
		if f.Distance20DHigh > -0.05 {
			rng = append(rng, "at 20d high")
		} else {
			rng = append(rng, fmt.Sprintf("%.1f%% below 20d high", -f.Distance20DHigh))
		}
	}
	if f.HasDistance20DLow {
		if f.Distance20DLow < 0.05 {
			rng = append(rng, "at 20d low")
		} else {
			rng = append(rng, fmt.Sprintf("%.1f%% above 20d low", f.Distance20DLow))
		}
	}
	if len(rng) > 0 {
		parts = append(parts, strings.Join(rng, ", "))
	}
	if f.HasVolatility20D {
		parts = append(parts, fmt.Sprintf("daily vol %.1f%%", f.Volatility20D))
	}
	return strings.Join(parts, " · ")
}

// Plain is the reader-friendly version used in alerts (D-097): one line of moves in plain periods
// (1 day / 1 week / 1 month = 1 / 5 / 20 trading sessions), the nearer end of the 1-month range, and the
// normal daily swing. Returns nil when no feature is available.
func (f PreMove) Plain() []string {
	var lines, moves []string
	if f.HasReturn1D {
		moves = append(moves, fmt.Sprintf("1 day %+.1f%%", f.Return1D))
	}
	if f.HasReturn5D {
		moves = append(moves, fmt.Sprintf("1 week %+.1f%%", f.Return5D))
	}
	if f.HasReturn20D {
		moves = append(moves, fmt.Sprintf("1 month %+.1f%%", f.Return20D))
	}
	if len(moves) > 0 {
		lines = append(lines, strings.Join(moves, " · "))
	}
	// Only the nearer end of the range: "1.5% below its 1-month high" says more than both distances.
	switch {
	case f.HasDistance20DHigh && f.HasDistance20DLow:
		if -f.Distance20DHigh <= f.Distance20DLow {
			lines = append(lines, nearHigh(f.Distance20DHigh))
		} else {
			lines = append(lines, nearLow(f.Distance20DLow))
		}
	case f.HasDistance20DHigh:
		lines = append(lines, nearHigh(f.Distance20DHigh))
	case f.HasDistance20DLow:
		lines = append(lines, nearLow(f.Distance20DLow))
	}
	if f.HasVolatility20D {
		lines = append(lines, fmt.Sprintf("Normal daily swing ±%.1f%%", f.Volatility20D))
	}
	return lines
}

func nearHigh(d float64) string {
	if d > -0.05 {
		return "At its 1-month high"
	}
	return fmt.Sprintf("%.1f%% below its 1-month high", -d)
}

func nearLow(d float64) string {
	if d < 0.05 {
		return "At its 1-month low"
	}
	return fmt.Sprintf("%.1f%% above its 1-month low", d)
}
