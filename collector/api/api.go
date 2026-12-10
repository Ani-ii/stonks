// Package api is the read-only signals API for a future trader app (F10, D-014, D-088). It only reads
// the database: signals, their filings, outcomes and prices. JSON field names are the versioned contract;
// add fields freely, but rename or remove only with a new SchemaVersion.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"stonks/evaluator"
	"stonks/pricesync"
	"stonks/store"
)

const SchemaVersion = 1

// Horizon is what every signal predicts (D-055): the move over the next full trading session after the
// filing becomes public, relative to the broad market. The evaluator measures exactly that (D-069).
const Horizon = "next_session_vs_nifty50"

type Filing struct {
	ID             int64  `json:"id"`
	Source         string `json:"source"`
	Symbol         string `json:"symbol,omitempty"`
	ScripCode      string `json:"scrip_code,omitempty"`
	ISIN           string `json:"isin,omitempty"`
	Company        string `json:"company"`
	Category       string `json:"category,omitempty"`
	Subcategory    string `json:"subcategory,omitempty"`
	Headline       string `json:"headline,omitempty"`
	AttachmentURL  string `json:"attachment_url,omitempty"`
	AttachmentName string `json:"attachment_name,omitempty"`
}

// Times are the three timestamps of D-009, in UTC RFC 3339.
type Times struct {
	Exchange  time.Time  `json:"exchange_time"`
	FirstSeen time.Time  `json:"first_seen_time"`
	Signal    time.Time  `json:"signal_time"`
	Notified  *time.Time `json:"notified_time,omitempty"`
}

type PreMove struct {
	AsOf            string   `json:"as_of"` // date of the last daily close used; only closes before the filing
	Return1D        *float64 `json:"return_1d_pct"`
	Return5D        *float64 `json:"return_5d_pct"`
	Return20D       *float64 `json:"return_20d_pct"`
	Distance20DHigh *float64 `json:"distance_20d_high_pct"`
	Distance20DLow  *float64 `json:"distance_20d_low_pct"`
	Volatility20D   *float64 `json:"volatility_20d_pct"`
}

type Outcome struct {
	Status         string  `json:"status"`
	EntryDate      string  `json:"entry_date,omitempty"`
	Label          string  `json:"actual_direction,omitempty"`
	Hit            bool    `json:"hit"`
	GapPct         float64 `json:"gap_pct"`
	OpenToClosePct float64 `json:"open_to_close_pct"`
	ExcessTotalPct float64 `json:"excess_total_pct"`
	ExitReason     string  `json:"exit_reason,omitempty"`
	TradePct       float64 `json:"trade_pct_after_costs"`
}

// BucketAccuracy is the scorecard group this signal belongs to (results or non-results filings, D-082).
type BucketAccuracy struct {
	Group    string  `json:"group"`
	N        int     `json:"n"`
	HitRate  float64 `json:"hit_rate"`
	AlwaysUp float64 `json:"always_up_rate"` // baseline on the same rows
	Note     string  `json:"note,omitempty"`
}

type Signal struct {
	SchemaVersion  int             `json:"schema_version"`
	ID             int64           `json:"id"`
	Model          string          `json:"model"`
	Direction      string          `json:"direction"` // UP, DOWN, NEUTRAL
	Confidence     float64         `json:"confidence"`
	Materiality    string          `json:"materiality"`
	Horizon        string          `json:"horizon"`
	Reason         string          `json:"reason"`
	Flags          []string        `json:"flags"`
	ModelDirection string          `json:"model_direction,omitempty"` // the model's own call when code overrode it (D-076)
	IsResults      bool            `json:"is_results"`
	Filing         Filing          `json:"filing"`
	Times          Times           `json:"times"`
	PreMove        *PreMove        `json:"pre_move"`
	Outcome        *Outcome        `json:"outcome"`
	BucketAccuracy *BucketAccuracy `json:"bucket_accuracy"`
}

type Server struct {
	DB  *sql.DB
	Now func() time.Time
}

func New(db *sql.DB) *Server { return &Server{DB: db, Now: time.Now} }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /v1/signals", s.listSignals)
	mux.HandleFunc("GET /v1/signals/{id}", s.getSignal)
	mux.HandleFunc("GET /v1/scorecard", s.scorecard)
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"schema_version": SchemaVersion, "error": msg})
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	if err := s.DB.PingContext(r.Context()); err != nil {
		fail(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"schema_version": SchemaVersion, "status": "ok"})
}

func (s *Server) hasTable(ctx context.Context, name string) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n)
	return n > 0, err
}

const signalCols = `s.id, s.model, UPPER(s.direction), s.confidence, s.materiality, s.reason, COALESCE(s.flags,''),
 COALESCE(s.model_direction,''), COALESCE(s.extraction_json,''), s.created_ms, s.notified_ms,
 a.id, a.source, COALESCE(a.symbol,''), COALESCE(a.scrip_code,''), COALESCE(a.isin,''), COALESCE(a.company,''),
 COALESCE(a.category,''), COALESCE(a.subcategory,''), COALESCE(a.headline,''), COALESCE(a.attachment_url,''),
 COALESCE(a.attachment_name,''), a.disseminated_ms, a.first_seen_ms`

const outcomeCols = `, o.status, o.entry_date, o.label, o.hit, o.gap_pct, o.open_close_pct, o.excess_total_pct, o.exit_reason, o.trade_pct`

// query returns signals matching where (applied to s/a) newest first.
func (s *Server) query(ctx context.Context, where string, args []any, limit int) ([]Signal, error) {
	withOutcomes, err := s.hasTable(ctx, "outcomes")
	if err != nil {
		return nil, err
	}
	q := `SELECT ` + signalCols
	if withOutcomes {
		q += outcomeCols + ` FROM signals s JOIN announcements a ON a.id = s.announcement_id LEFT JOIN outcomes o ON o.signal_id = s.id`
	} else {
		q += ` FROM signals s JOIN announcements a ON a.id = s.announcement_id`
	}
	q += ` WHERE ` + where + ` ORDER BY s.created_ms DESC, s.id DESC LIMIT ?`
	rows, err := s.DB.QueryContext(ctx, q, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Signal
	for rows.Next() {
		var sg Signal
		var flags, extraction string
		var created, disseminated, firstSeen int64
		var notified sql.NullInt64
		dst := []any{&sg.ID, &sg.Model, &sg.Direction, &sg.Confidence, &sg.Materiality, &sg.Reason, &flags,
			&sg.ModelDirection, &extraction, &created, &notified,
			&sg.Filing.ID, &sg.Filing.Source, &sg.Filing.Symbol, &sg.Filing.ScripCode, &sg.Filing.ISIN, &sg.Filing.Company,
			&sg.Filing.Category, &sg.Filing.Subcategory, &sg.Filing.Headline, &sg.Filing.AttachmentURL,
			&sg.Filing.AttachmentName, &disseminated, &firstSeen}
		var st, entry, label, exit sql.NullString
		var hit sql.NullInt64
		var gap, oc, excess, trade sql.NullFloat64
		if withOutcomes {
			dst = append(dst, &st, &entry, &label, &hit, &gap, &oc, &excess, &exit, &trade)
		}
		if err := rows.Scan(dst...); err != nil {
			return nil, err
		}
		sg.SchemaVersion, sg.Horizon = SchemaVersion, Horizon
		sg.ModelDirection = strings.ToUpper(sg.ModelDirection)
		sg.Flags = []string{}
		for _, f := range strings.Split(flags, ",") {
			if f = strings.TrimSpace(f); f != "" {
				sg.Flags = append(sg.Flags, f)
			}
		}
		if extraction != "" {
			var x struct {
				IsResults bool `json:"is_results"`
			}
			if json.Unmarshal([]byte(extraction), &x) == nil {
				sg.IsResults = x.IsResults
			}
		}
		sg.Times = Times{Exchange: time.UnixMilli(disseminated).UTC(), FirstSeen: time.UnixMilli(firstSeen).UTC(), Signal: time.UnixMilli(created).UTC()}
		if notified.Valid {
			t := time.UnixMilli(notified.Int64).UTC()
			sg.Times.Notified = &t
		}
		if st.Valid {
			sg.Outcome = &Outcome{Status: st.String, EntryDate: entry.String, Label: label.String, Hit: hit.Int64 == 1,
				GapPct: gap.Float64, OpenToClosePct: oc.Float64, ExcessTotalPct: excess.Float64, ExitReason: exit.String, TradePct: trade.Float64}
		}
		out = append(out, sg)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.enrich(ctx, out, withOutcomes)
}

func opt(ok bool, v float64) *float64 {
	if !ok {
		return nil
	}
	return &v
}

// storedPreMove reads the pre-move features the runner stored for a signal (ml_rows, D-105): bonus/split adjusted
// since D-111. nil when there are none.
func (s *Server) storedPreMove(ctx context.Context, id int64) (*PreMove, error) {
	var js string
	err := s.DB.QueryRowContext(ctx, `SELECT features_json FROM ml_rows WHERE signal_id = ?`, id).Scan(&js)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f struct {
		AsOf string   `json:"pre_as_of"`
		R1   *float64 `json:"pre_1d_pct"`
		R5   *float64 `json:"pre_5d_pct"`
		R20  *float64 `json:"pre_20d_pct"`
		High *float64 `json:"pre_from_20d_high_pct"`
		Low  *float64 `json:"pre_from_20d_low_pct"`
		Vol  *float64 `json:"pre_vol_20d_pct"`
	}
	if err := json.Unmarshal([]byte(js), &f); err != nil || f.AsOf == "" {
		return nil, err
	}
	return &PreMove{AsOf: f.AsOf, Return1D: f.R1, Return5D: f.R5, Return20D: f.R20, Distance20DHigh: f.High, Distance20DLow: f.Low, Volatility20D: f.Vol}, nil
}

// enrich adds pre-move features (as stored for the signal, else from stored daily prices cut at a price jump;
// closes before the filing only) and the
// accuracy of each signal's scorecard group for its model.
func (s *Server) enrich(ctx context.Context, sigs []Signal, withOutcomes bool) error {
	hasPrices, err := s.hasTable(ctx, "prices")
	if err != nil {
		return err
	}
	hasML, err := s.hasTable(ctx, "ml_rows")
	if err != nil {
		return err
	}
	ev := store.NewEval(s.DB)
	cards := map[string]evaluator.Card{}
	for i := range sigs {
		sg := &sigs[i]
		if hasML {
			if sg.PreMove, err = s.storedPreMove(ctx, sg.ID); err != nil {
				return err
			}
		}
		if hasPrices && sg.PreMove == nil {
			pub := sg.Times.Exchange
			from, to := pub.AddDate(0, 0, -60).Format("2006-01-02"), pub.AddDate(0, 0, 1).Format("2006-01-02")
			bars, _, err := pricesync.FindBars(ctx, ev, sg.Filing.Source, sg.Filing.Symbol, sg.Filing.ScripCode, sg.Filing.ISIN, from, to)
			if err != nil {
				return err
			}
			bars, _ = pricesync.SinceJump(bars)
			if f, asOf := evaluator.PreMoveAt(bars, pub); asOf != "" {
				sg.PreMove = &PreMove{AsOf: asOf,
					Return1D: opt(f.HasReturn1D, f.Return1D), Return5D: opt(f.HasReturn5D, f.Return5D), Return20D: opt(f.HasReturn20D, f.Return20D),
					Distance20DHigh: opt(f.HasDistance20DHigh, f.Distance20DHigh), Distance20DLow: opt(f.HasDistance20DLow, f.Distance20DLow),
					Volatility20D: opt(f.HasVolatility20D, f.Volatility20D)}
			}
		}
		if withOutcomes {
			card, ok := cards[sg.Model]
			if !ok {
				rows, err := ev.ScoredRows(ctx, sg.Model)
				if err != nil {
					return err
				}
				card = evaluator.BuildCard(rows)
				cards[sg.Model] = card
			}
			name := "non-results filings"
			if sg.IsResults {
				name = "results filings"
			}
			for _, g := range card.Groups {
				if g.Name != name {
					continue
				}
				ba := &BucketAccuracy{Group: g.Name, N: g.N}
				if g.N > 0 {
					ba.HitRate = float64(g.Hits) / float64(g.N)
					ba.AlwaysUp = float64(g.Labels["UP"]) / float64(g.N)
				}
				if g.N < 100 {
					ba.Note = "fewer than 100 scored signals: anecdotal"
				}
				sg.BucketAccuracy = ba
			}
		}
	}
	return nil
}

// listSignals: GET /v1/signals?since=<RFC3339>&model=<name>&direction=UP&limit=100
func (s *Server) listSignals(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	where, args := []string{"1=1"}, []any{}
	if v := q.Get("since"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			fail(w, http.StatusBadRequest, "since must be RFC 3339, e.g. 2026-11-30T00:00:00Z")
			return
		}
		where, args = append(where, "s.created_ms >= ?"), append(args, t.UnixMilli())
	}
	if v := q.Get("model"); v != "" {
		where, args = append(where, "s.model = ?"), append(args, v)
	}
	if v := q.Get("direction"); v != "" {
		v = strings.ToUpper(v)
		if v != "UP" && v != "DOWN" && v != "NEUTRAL" {
			fail(w, http.StatusBadRequest, "direction must be UP, DOWN or NEUTRAL")
			return
		}
		where, args = append(where, "UPPER(s.direction) = ?"), append(args, v)
	}
	limit := 100
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000 {
			fail(w, http.StatusBadRequest, "limit must be 1-1000")
			return
		}
		limit = n
	}
	sigs, err := s.query(r.Context(), strings.Join(where, " AND "), args, limit)
	if err != nil {
		fail(w, http.StatusInternalServerError, "query failed")
		return
	}
	if sigs == nil {
		sigs = []Signal{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"schema_version": SchemaVersion, "count": len(sigs), "signals": sigs})
}

func (s *Server) getSignal(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, http.StatusBadRequest, "id must be a number")
		return
	}
	sigs, err := s.query(r.Context(), "s.id = ?", []any{id}, 1)
	if err != nil {
		fail(w, http.StatusInternalServerError, "query failed")
		return
	}
	if len(sigs) == 0 {
		fail(w, http.StatusNotFound, "no such signal")
		return
	}
	writeJSON(w, http.StatusOK, sigs[0])
}

// scorecard: GET /v1/scorecard?model=<name>. A model is required: never mix models (D-073).
func (s *Server) scorecard(w http.ResponseWriter, r *http.Request) {
	model := r.URL.Query().Get("model")
	if model == "" {
		fail(w, http.StatusBadRequest, "model is required (never mix models in a scorecard)")
		return
	}
	ok, err := s.hasTable(r.Context(), "outcomes")
	if err != nil {
		fail(w, http.StatusInternalServerError, "query failed")
		return
	}
	var card evaluator.Card
	if ok {
		rows, err := store.NewEval(s.DB).ScoredRows(r.Context(), model)
		if err != nil {
			fail(w, http.StatusInternalServerError, "query failed")
			return
		}
		card = evaluator.BuildCard(rows)
	} else {
		card = evaluator.BuildCard(nil)
	}
	writeJSON(w, http.StatusOK, map[string]any{"schema_version": SchemaVersion, "model": model, "card": cardJSON(card)})
}

type groupJSON struct {
	Name         string         `json:"name"`
	N            int            `json:"n"`
	Hits         int            `json:"hits"`
	ActualLabels map[string]int `json:"actual_directions"`
	ProfitUpHits int            `json:"profit_up_baseline_hits"`
	ProfitUpRows int            `json:"profit_up_rows_with_figures"`
}

func cardJSON(c evaluator.Card) map[string]any {
	groups := make([]groupJSON, 0, len(c.Groups))
	for _, g := range c.Groups {
		groups = append(groups, groupJSON{Name: g.Name, N: g.N, Hits: g.Hits, ActualLabels: g.Labels, ProfitUpHits: g.ProfitHits, ProfitUpRows: g.ProfitN})
	}
	return map[string]any{
		"outcomes": c.Total, "status": c.Status, "duplicates_removed": c.Duplicates,
		"duplicate_groups_disagreeing": c.DupDisagree, "excluded_by_flag": c.Excluded, "soft_flags": c.SoftFlags,
		"groups": groups, "note": "groups[0] is the headline; all rates in a group use the same rows",
	}
}
