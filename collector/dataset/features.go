// Package dataset builds the training data for a later model (D-105, D-056). For every signal, whatever
// its direction and whether it was alerted or not, it stores a snapshot of what was known when the signal
// was made (Features), and later a label from Upstox 5-minute candles: what a long and a short paper trade
// would have returned (Labeller). Nothing here changes a signal, an alert or a posted trade.
package dataset

import (
	"context"
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"time"

	"stonks/analyzer"
	"stonks/announce"
	"stonks/evaluator"
	"stonks/store"
	"stonks/upstox"
)

var IST = announce.IST

// FeatureVersion changes whenever a feature is added, removed or computed differently: rows of different
// versions must not be mixed without care.
const FeatureVersion = 1

// Features is one signal as known when it was made. Pointers are null when the value was not available
// (missing price history, no figures, no live quote), which is not the same as zero.
type Features struct {
	Version    int  `json:"v"`
	Backfilled bool `json:"backfilled"` // rebuilt later from stored data: no live quote

	// The filing.
	Source      string `json:"source"`
	Category    string `json:"category"`
	Subcategory string `json:"subcategory"`

	// The model's answer.
	Model          string  `json:"model"`
	Direction      string  `json:"direction"`
	Confidence     float64 `json:"confidence"`
	Materiality    string  `json:"materiality"`
	Flags          string  `json:"flags"`
	ModelDirection string  `json:"model_direction"` // the model's own call when code overrode it (D-076)
	TextChars      int     `json:"text_chars"`
	AlertGate      bool    `json:"alert_gate"` // passed the alert thresholds (backfill: was alerted)

	// Results figures (D-076): growth in %, null when not a results filing or a figure is missing.
	IsResults     bool     `json:"is_results"`
	ProfitYoYPct  *float64 `json:"profit_yoy_pct"`
	ProfitQoQPct  *float64 `json:"profit_qoq_pct"`
	RevenueYoYPct *float64 `json:"revenue_yoy_pct"`
	RevenueQoQPct *float64 `json:"revenue_qoq_pct"`

	// Timing, IST.
	FiledMinute  int    `json:"filed_minute"`   // minutes after midnight
	Weekday      int    `json:"weekday"`        // 0 = Sunday
	Session      string `json:"session"`        // pre_open | market_hours | after_close | weekend
	SeenAfterS   *int64 `json:"seen_after_s"`   // filing to our first sight
	SignalAfterS int64  `json:"signal_after_s"` // filing to signal
	Backlog      bool   `json:"backlog"`

	// Before the filing, from daily closes completed before it (D-084).
	PreAsOf        string   `json:"pre_as_of"`
	Pre1DPct       *float64 `json:"pre_1d_pct"`
	Pre5DPct       *float64 `json:"pre_5d_pct"`
	Pre20DPct      *float64 `json:"pre_20d_pct"`
	PreFromHighPct *float64 `json:"pre_from_20d_high_pct"`
	PreFromLowPct  *float64 `json:"pre_from_20d_low_pct"`
	PreVol20DPct   *float64 `json:"pre_vol_20d_pct"`

	// Live quote at signal time (Upstox), only when the stock traded that day.
	TodayPct *float64 `json:"today_pct"`
}

// Input is what Build needs.
type Input struct {
	Row       store.Row
	Sig       analyzer.Signal
	TextChars int
	Created   time.Time
	Gate      bool
	Bars      []evaluator.Bar // daily bars around the filing; nil = no pre-move features
	Quote     *upstox.Quote   // live quote at signal time; nil = none
}

// Build computes the features. Pure: no database, no network.
func Build(in Input) Features {
	a, s := in.Row.A, in.Sig
	f := Features{
		Version: FeatureVersion, Source: a.Source, Category: a.Category, Subcategory: a.Subcategory,
		Model: s.Model, Direction: s.Direction, Confidence: s.Confidence, Materiality: s.Materiality, Flags: s.Flags,
		ModelDirection: s.ModelDirection, TextChars: in.TextChars, AlertGate: in.Gate, Backlog: in.Row.Backlog,
	}
	if x := s.Extraction; x != nil {
		f.IsResults = x.IsResults
		f.ProfitYoYPct = growth(x.NetProfit.Current, x.NetProfit.YearAgo)
		f.ProfitQoQPct = growth(x.NetProfit.Current, x.NetProfit.Previous)
		f.RevenueYoYPct = growth(x.Revenue.Current, x.Revenue.YearAgo)
		f.RevenueQoQPct = growth(x.Revenue.Current, x.Revenue.Previous)
	}

	filed := a.DisseminatedAt.In(IST)
	f.FiledMinute = filed.Hour()*60 + filed.Minute()
	f.Weekday = int(filed.Weekday())
	f.Session = Session(filed)
	if !in.Row.FirstSeen.IsZero() && !in.Row.Backlog {
		v := int64(in.Row.FirstSeen.Sub(a.DisseminatedAt).Seconds())
		f.SeenAfterS = &v
	}
	f.SignalAfterS = int64(in.Created.Sub(a.DisseminatedAt).Seconds())

	if len(in.Bars) > 0 {
		f.setPreMove(in.Bars, a.DisseminatedAt)
	}
	if q := in.Quote; q != nil && !q.TradeTime.IsZero() && q.PrevClose > 0 &&
		q.TradeTime.In(IST).Format("2006-01-02") == in.Created.In(IST).Format("2006-01-02") {
		v := round(q.ChangePct())
		f.TodayPct = &v
	}
	return f
}

func (f *Features) setPreMove(bars []evaluator.Bar, filed time.Time) {
	p, asOf := evaluator.PreMoveAt(bars, filed)
	f.PreAsOf = asOf
	f.Pre1DPct = opt(p.Return1D, p.HasReturn1D)
	f.Pre5DPct = opt(p.Return5D, p.HasReturn5D)
	f.Pre20DPct = opt(p.Return20D, p.HasReturn20D)
	f.PreFromHighPct = opt(p.Distance20DHigh, p.HasDistance20DHigh)
	f.PreFromLowPct = opt(p.Distance20DLow, p.HasDistance20DLow)
	f.PreVol20DPct = opt(p.Volatility20D, p.HasVolatility20D)
}

// FixPreMove recomputes the pre-move features of a stored row from better bars (D-111), using only bars up to
// the day the row used (pre_as_of), so it never knows more than the original. It returns the new JSON and
// whether a value changed by more than 0.01 points or was missing before.
func FixPreMove(featuresJSON string, bars []evaluator.Bar, filed time.Time) (string, bool, error) {
	var f Features
	if err := json.Unmarshal([]byte(featuresJSON), &f); err != nil {
		return "", false, err
	}
	var upTo []evaluator.Bar
	for _, b := range bars {
		if b.Date <= f.PreAsOf {
			upTo = append(upTo, b)
		}
	}
	g := f
	g.setPreMove(upTo, filed)
	if f.PreAsOf == "" || g.PreAsOf != f.PreAsOf {
		return featuresJSON, false, nil
	}
	changed := false
	for _, v := range [][2]*float64{{f.Pre1DPct, g.Pre1DPct}, {f.Pre5DPct, g.Pre5DPct}, {f.Pre20DPct, g.Pre20DPct},
		{f.PreFromHighPct, g.PreFromHighPct}, {f.PreFromLowPct, g.PreFromLowPct}, {f.PreVol20DPct, g.PreVol20DPct}} {
		if (v[0] == nil) != (v[1] == nil) || (v[0] != nil && math.Abs(*v[0]-*v[1]) > 0.01) {
			changed = true
		}
	}
	if !changed {
		return featuresJSON, false, nil
	}
	b, err := json.Marshal(g)
	return string(b), true, err
}

// Session names the part of the trading week a filing came in.
func Session(t time.Time) string {
	t = t.In(IST)
	if t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
		return "weekend"
	}
	switch m := t.Hour()*60 + t.Minute(); {
	case m < 9*60+15:
		return "pre_open"
	case m < 15*60+30:
		return "market_hours"
	}
	return "after_close"
}

func growth(cur, base *float64) *float64 {
	if cur == nil || base == nil || *base == 0 {
		return nil
	}
	v := round((*cur - *base) / math.Abs(*base) * 100)
	return &v
}

func opt(v float64, ok bool) *float64 {
	if !ok {
		return nil
	}
	v = round(v)
	return &v
}

func round(v float64) float64 { return math.Round(v*1e4) / 1e4 }

// Columns lists the feature names in a fixed order (the JSON keys), for the CSV export.
func Columns() []string {
	t := reflect.TypeOf(Features{})
	out := make([]string, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		out = append(out, strings.Split(t.Field(i).Tag.Get("json"), ",")[0])
	}
	return out
}

// Snapshotter stores the features of new signals (runner) and of old ones (backfill).
type Snapshotter struct {
	Save  func(ctx context.Context, signalID int64, version int, featuresJSON string, backfilled bool, now time.Time) error
	Bars  func(ctx context.Context, a announce.Announcement) ([]evaluator.Bar, error) // nil = no pre-move features
	Quote func(ctx context.Context, a announce.Announcement) (upstox.Quote, error)    // nil = no live quote
	Now   func() time.Time
}

// Take builds and stores one snapshot. Price lookups that fail leave those features null; only a failed
// save is an error.
func (s *Snapshotter) Take(ctx context.Context, signalID int64, in Input, backfilled bool) error {
	if s.Bars != nil && in.Bars == nil {
		if b, err := s.Bars(ctx, in.Row.A); err == nil {
			in.Bars = b
		}
	}
	if s.Quote != nil && in.Quote == nil && !backfilled {
		if q, err := s.Quote(ctx, in.Row.A); err == nil {
			in.Quote = &q
		}
	}
	f := Build(in)
	f.Backfilled = backfilled
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	return s.Save(ctx, signalID, FeatureVersion, string(b), backfilled, now())
}

// Backfill snapshots stored signals that have no row yet, up to limit, and returns how many it stored.
// Features that depend on the moment (live quote) stay null; pre-move features are rebuilt from the
// stored daily closes, which use only bars completed before the filing, so they match a live snapshot.
func (s *Snapshotter) Backfill(ctx context.Context, list []store.Unsnapshotted) (int, error) {
	n := 0
	for _, u := range list {
		sig := analyzer.Signal{Model: u.Model, Direction: u.Direction, Confidence: u.Confidence, Materiality: u.Materiality,
			Flags: u.Flags, ModelDirection: u.ModelDirection}
		if u.ExtractionJSON != "" {
			var x analyzer.Extraction
			if err := json.Unmarshal([]byte(u.ExtractionJSON), &x); err == nil {
				sig.Extraction = &x
			}
		}
		in := Input{Row: u.Row, Sig: sig, TextChars: u.TextChars, Created: time.UnixMilli(u.CreatedMs), Gate: u.Alerted}
		if err := s.Take(ctx, u.SignalID, in, true); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
