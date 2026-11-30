// Package pricesync downloads the daily price files into the prices table and looks up a stock's bars.
// Shared by cmd/evaluate (scoring) and cmd/runner (pre-move line in alerts, D-084). Moved unchanged in
// behaviour from cmd/evaluate (D-072).
package pricesync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"stonks/evaluator"
	"stonks/prices"
	"stonks/store"
)

var ist = time.FixedZone("IST", 5*3600+30*60)

const day = "2006-01-02"

type Options struct {
	IndexName string        // index row in the NSE index file, e.g. "Nifty 50"
	UseBSE    bool          // also download BSE bhavcopy
	NSEBase   string        // prices.NSEBase, or a test server
	BSEBase   string        // prices.BSEBase, or a test server
	Pause     time.Duration // pause between downloads
	Out       io.Writer     // progress and warnings
}

type job struct {
	src   string
	url   func(time.Time) string
	parse func([]byte) ([]prices.DayBar, error)
}

// Fetch downloads every missing weekday file between from and to, newest first, and returns how many files
// arrived per source. Holidays (404) are remembered for past dates. A web page instead of a file (what BSE
// sends for dates it has no file for) counts as "no file" only after a real file arrived from that source in
// this run, so a block page cannot silently mark everything as missing. A source that fails 5 times in a
// row, or returns a file in an unexpected format, is skipped for the rest of the run.
func Fetch(ctx context.Context, ev *store.Eval, from, to, today time.Time, o Options) (map[string]int, error) {
	cl := prices.NewClient()
	jobs := []job{
		{"NSE", func(d time.Time) string { return prices.NSEBhavURL(o.NSEBase, d) },
			func(b []byte) ([]prices.DayBar, error) { return prices.ParseUDiFF(b, "NSE") }},
		{"IDX", func(d time.Time) string { return prices.NSEIndexURL(o.NSEBase, d) },
			func(b []byte) ([]prices.DayBar, error) {
				bar, err := prices.ParseNSEIndex(b, o.IndexName)
				if err != nil {
					return nil, err
				}
				return []prices.DayBar{bar}, nil
			}},
	}
	if o.UseBSE {
		jobs = append(jobs, job{"BSE", func(d time.Time) string { return prices.BSEBhavURL(o.BSEBase, d) },
			func(b []byte) ([]prices.DayBar, error) { return prices.ParseUDiFF(b, "BSE") }})
	}
	out := o.Out
	if out == nil {
		out = io.Discard
	}
	todayStr := today.In(ist).Format(day)
	streak := map[string]int{}
	got := map[string]int{}
	from, to = from.In(ist), to.In(ist)
	start := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, ist)
	end := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, ist)
	for d := end; !d.Before(start); d = d.AddDate(0, 0, -1) {
		if wd := d.Weekday(); wd == time.Saturday || wd == time.Sunday {
			continue
		}
		date := d.Format(day)
		for _, j := range jobs {
			if ctx.Err() != nil {
				return got, ctx.Err()
			}
			if streak[j.src] >= 5 {
				continue
			}
			if has, err := ev.HasDay(ctx, j.src, date); err != nil || has {
				continue
			}
			data, err := cl.Get(ctx, j.url(d))
			time.Sleep(o.Pause)
			switch {
			case errors.Is(err, prices.ErrNotFound):
				if date < todayStr {
					_ = ev.SaveDay(ctx, j.src, date, "NOT_FOUND", nil, time.Now())
				}
				streak[j.src] = 0
				continue
			case errors.Is(err, prices.ErrHTML):
				if got[j.src] > 0 && date < todayStr {
					_ = ev.SaveDay(ctx, j.src, date, "NOT_FOUND", nil, time.Now())
					streak[j.src] = 0
					continue
				}
				streak[j.src]++
				if streak[j.src] == 5 {
					fmt.Fprintf(out, "WARN %s: got web pages instead of files 5 times in a row (blocked, or no files for these dates); skipped for this run\n", j.src)
				}
				continue
			case err != nil:
				streak[j.src]++
				fmt.Fprintf(out, "WARN %s %s: %v\n", j.src, date, err)
				continue
			}
			bars, err := j.parse(data)
			if err != nil {
				streak[j.src] = 5 // wrong format: stop this source and show the reason once
				fmt.Fprintf(out, "WARN %s %s: %v\nWARN %s skipped for this run\n", j.src, date, err, j.src)
				continue
			}
			if err := ev.SaveDay(ctx, j.src, date, "OK", bars, time.Now()); err != nil {
				return got, fmt.Errorf("save prices: %w", err)
			}
			streak[j.src] = 0
			got[j.src]++
		}
	}
	return got, nil
}

// FindBars looks for the stock's daily bars: first under the filing's own exchange code, then by ISIN on
// NSE, then by ISIN on BSE. Returns the source that had them ("" when none did).
func FindBars(ctx context.Context, ev *store.Eval, source, symbol, scrip, isin, from, to string) ([]evaluator.Bar, string, error) {
	type try struct{ src, code, isin string }
	var tries []try
	if source == "NSE" && symbol != "" {
		tries = append(tries, try{"NSE", symbol, ""})
	}
	if source == "BSE" && scrip != "" {
		tries = append(tries, try{"BSE", scrip, ""})
	}
	if isin != "" {
		tries = append(tries, try{"NSE", "", isin}, try{"BSE", "", isin})
	}
	for _, t := range tries {
		var bars []evaluator.Bar
		var err error
		if t.isin != "" {
			bars, err = ev.BarsByISIN(ctx, t.src, t.isin, from, to)
		} else {
			bars, err = ev.Bars(ctx, t.src, t.code, from, to)
		}
		if err != nil {
			return nil, "", err
		}
		if len(bars) > 0 {
			return bars, t.src, nil
		}
	}
	return nil, "", nil
}
