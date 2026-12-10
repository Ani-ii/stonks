package pricesync

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"stonks/evaluator"
	"stonks/store"
	"stonks/upstox"
)

// Daily is the part of upstox.Client used here (a fake in tests).
type Daily interface {
	Daily(ctx context.Context, key, from, to string) ([]upstox.Candle, error)
}

// UpstoxWait caps the Upstox calls of one lookup, so an alert waits at most this long before the bhavcopy is
// used instead.
var UpstoxWait = 5 * time.Second

// Series is a daily series from Upstox and the bhavcopy together (G2, D-108). On a day both have, the bhavcopy
// wins: the open and close Upstox shows for its newest session can differ from the official one (U-38). The exception is
// a day Upstox has rescaled for a later bonus or split, where the raw bhavcopy price would look like a crash
// (D-110).
type Series struct {
	Bars     []evaluator.Bar
	Upstox   int      // days taken from Upstox
	Bhav     int      // days taken from the bhavcopy
	Src      string   // exchange of the stock bars ("NSE"/"BSE"), "IDX" for the index, "" when none
	Mismatch []string // shared days whose closes differ by more than MaxCloseDiffPct (bhavcopy used)
	Adjusted []string // shared days rescaled by Upstox for a bonus or split (Upstox used)
	UpErr    error    // Upstox failed or was not asked; the series is the bhavcopy only
}

// MaxCloseDiffPct is the close difference between Upstox and the bhavcopy that is logged as a mismatch.
const MaxCloseDiffPct = 0.1

// AdjustedDiffPct is the difference of both high and low, in the same direction, above which Upstox has
// rescaled the day (bonus, split).
const AdjustedDiffPct = 0.5

// rescaled reports whether u is b at another price scale. It looks at high and low only: on the newest day
// Upstox's open and close can be provisional (U-38).
func rescaled(u, b evaluator.Bar) bool {
	h, l := (u.High/b.High-1)*100, (u.Low/b.Low-1)*100
	return (h > AdjustedDiffPct && l > AdjustedDiffPct) || (h < -AdjustedDiffPct && l < -AdjustedDiffPct)
}

// Note is a short log line about what was unusual in the series ("" when both sources agreed).
func (s Series) Note() string {
	var p []string
	if s.UpErr != nil {
		p = append(p, "upstox: "+s.UpErr.Error())
	}
	if len(s.Mismatch) > 0 {
		p = append(p, "upstox close differs, bhavcopy used on "+strings.Join(s.Mismatch, ", "))
	}
	if n := len(s.Adjusted); n > 0 {
		p = append(p, fmt.Sprintf("%d day(s) adjusted by upstox for a bonus or split, last %s", n, s.Adjusted[n-1]))
	}
	return strings.Join(p, "; ")
}

// CandleBars turns Upstox daily candles into bars dated in IST.
func CandleBars(c []upstox.Candle) []evaluator.Bar {
	out := make([]evaluator.Bar, 0, len(c))
	for _, x := range c {
		if x.Close <= 0 {
			continue
		}
		out = append(out, evaluator.Bar{Date: x.T.In(ist).Format(day), Open: x.Open, High: x.High, Low: x.Low, Close: x.Close, Volume: x.Volume})
	}
	return out
}

// Merge returns the days of both sources, oldest first. The bhavcopy wins on shared days, except where Upstox
// has rescaled the day or the bhavcopy row lacks a price.
func Merge(up, bhav []evaluator.Bar) Series {
	byDay := make(map[string]evaluator.Bar, len(up)+len(bhav))
	var s Series
	for _, b := range up {
		byDay[b.Date] = b
	}
	s.Upstox = len(byDay)
	for _, b := range bhav {
		if u, ok := byDay[b.Date]; ok {
			if b.Open <= 0 || b.High <= 0 || b.Low <= 0 || b.Close <= 0 {
				continue
			}
			if rescaled(u, b) {
				s.Adjusted = append(s.Adjusted, b.Date)
				continue
			}
			if math.Abs(u.Close/b.Close-1)*100 > MaxCloseDiffPct {
				s.Mismatch = append(s.Mismatch, b.Date)
			}
			s.Upstox--
		}
		byDay[b.Date] = b
		s.Bhav++
	}
	for _, b := range byDay {
		s.Bars = append(s.Bars, b)
	}
	sort.Slice(s.Bars, func(i, j int) bool { return s.Bars[i].Date < s.Bars[j].Date })
	sort.Strings(s.Mismatch)
	sort.Strings(s.Adjusted)
	return s
}

// IndexBars returns the Nifty 50 daily bars from..to: Upstox (`NSE_INDEX|Nifty 50`) merged with the NSE index
// file stored as IDX. Other index names, or up == nil, use the stored file only.
func IndexBars(ctx context.Context, ev *store.Eval, up Daily, name, from, to string) (Series, error) {
	bhav, err := ev.Bars(ctx, "IDX", name, from, to)
	if err != nil {
		return Series{}, err
	}
	var candles []upstox.Candle
	upErr := fmt.Errorf("not asked")
	if up != nil && name == "Nifty 50" {
		uctx, cancel := context.WithTimeout(ctx, UpstoxWait)
		candles, upErr = up.Daily(uctx, upstox.Nifty50, from, to)
		cancel()
		if upErr == nil && len(candles) == 0 {
			upErr = upstox.ErrNoData
		}
	}
	s := Merge(CandleBars(candles), bhav)
	s.UpErr = upErr
	if len(s.Bars) > 0 {
		s.Src = "IDX"
	}
	return s, nil
}

// StockBars returns the stock's daily bars from..to: Upstox by ISIN (NSE, then BSE) merged with the bhavcopy of
// the same exchange. Without Upstox candles (no client, no ISIN, unknown instrument, error)
// it is FindBars on the bhavcopy, as before D-108.
func StockBars(ctx context.Context, ev *store.Eval, up Daily, isin, source, symbol, scrip, from, to string) (Series, error) {
	upErr := fmt.Errorf("not asked")
	if up != nil && isin != "" {
		uctx, cancel := context.WithTimeout(ctx, UpstoxWait)
		defer cancel()
		for _, key := range upstox.Keys(isin) {
			candles, err := up.Daily(uctx, key, from, to)
			if err == nil && len(candles) == 0 {
				err = upstox.ErrNoData
			}
			if err != nil {
				upErr = err
				if uctx.Err() != nil {
					break
				}
				continue
			}
			exch := strings.SplitN(key, "_", 2)[0] // "NSE_EQ|..." -> NSE
			bhav, err := ev.BarsByISIN(ctx, exch, isin, from, to)
			if err != nil {
				return Series{}, err
			}
			s := Merge(CandleBars(candles), bhav)
			s.Src = exch
			return s, nil
		}
	} else if up != nil {
		upErr = fmt.Errorf("no ISIN")
	}
	bars, src, err := FindBars(ctx, ev, source, symbol, scrip, isin, from, to)
	if err != nil {
		return Series{}, err
	}
	return Series{Bars: bars, Bhav: len(bars), Src: src, UpErr: upErr}, nil
}

// Between returns the bars dated from..to (inclusive) of a sorted series.
func Between(bars []evaluator.Bar, from, to string) []evaluator.Bar {
	var out []evaluator.Bar
	for _, b := range bars {
		if b.Date >= from && b.Date <= to {
			out = append(out, b)
		}
	}
	return out
}
