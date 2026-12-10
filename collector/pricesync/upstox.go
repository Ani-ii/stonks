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

// Series is a daily series taken from Upstox first, with the bhavcopy filling the days Upstox does not have
// (G2, D-108). Upstox publishes a session only after the day (sometimes after midnight); the bhavcopy often
// comes earlier in the evening, so the latest day may come from the bhavcopy.
type Series struct {
	Bars     []evaluator.Bar
	Upstox   int      // days from Upstox
	Bhav     int      // days filled from the bhavcopy
	Src      string   // exchange of the stock bars ("NSE"/"BSE"), "IDX" for the index, "" when none
	Mismatch []string // days on both sources whose closes differ by more than MaxCloseDiffPct
	UpErr    error    // Upstox failed or was not asked; the series is the bhavcopy only
}

// MaxCloseDiffPct is the close difference between Upstox and the bhavcopy that is logged as a mismatch.
const MaxCloseDiffPct = 0.1

// Note is a short log line about where the series came from ("" when it is Upstox only and matched).
func (s Series) Note() string {
	var p []string
	if s.UpErr != nil {
		p = append(p, "upstox: "+s.UpErr.Error())
	}
	if s.Bhav > 0 && s.Upstox > 0 {
		p = append(p, fmt.Sprintf("%d day(s) from the bhavcopy", s.Bhav))
	}
	if len(s.Mismatch) > 0 {
		p = append(p, "close differs from the bhavcopy on "+strings.Join(s.Mismatch, ", "))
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

// Merge returns the Upstox bars plus the bhavcopy bars of the days Upstox lacks, oldest first.
func Merge(up, bhav []evaluator.Bar) Series {
	byDay := make(map[string]evaluator.Bar, len(up)+len(bhav))
	var s Series
	for _, b := range up {
		byDay[b.Date] = b
	}
	s.Upstox = len(byDay)
	for _, b := range bhav {
		u, ok := byDay[b.Date]
		if !ok {
			byDay[b.Date] = b
			s.Bhav++
			continue
		}
		if b.Close > 0 && math.Abs(u.Close/b.Close-1)*100 > MaxCloseDiffPct {
			s.Mismatch = append(s.Mismatch, b.Date)
		}
	}
	for _, b := range byDay {
		s.Bars = append(s.Bars, b)
	}
	sort.Slice(s.Bars, func(i, j int) bool { return s.Bars[i].Date < s.Bars[j].Date })
	sort.Strings(s.Mismatch)
	return s
}

// IndexBars returns the Nifty 50 daily bars from..to: Upstox (`NSE_INDEX|Nifty 50`), then the NSE index file
// stored as IDX. Other index names, or up == nil, use the stored file only.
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

// StockBars returns the stock's daily bars from..to: Upstox by ISIN (NSE, then BSE), with the bhavcopy of the
// same exchange filling missing days. Without Upstox candles (no client, no ISIN, unknown instrument, error)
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
