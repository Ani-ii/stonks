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
