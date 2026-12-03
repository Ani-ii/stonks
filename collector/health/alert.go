package health

import (
	"fmt"
	"time"
)

// AlertState remembers what was already alerted, so each episode sends one message (D-092).
// It is kept in a small JSON file between runs of `status -alert`.
type AlertState struct {
	StaleSinceMs int64 `json:"stale_since_ms"` // newest row time when the STALE alert went out; 0 = not stale
	GapFromMs    int64 `json:"gap_from_ms"`    // From of the newest gap already reported
	// Per exchange (D-094): newest row time of that exchange when its STALE alert went out; absent = not stale.
	SourceStaleMs map[string]int64 `json:"source_stale_ms,omitempty"`
}

func (r Report) newest() time.Time {
	var n time.Time
	for _, t := range r.LastSeen {
		if t.After(n) {
			n = t
		}
	}
	return n
}

// Alerts decides which messages to send for this report:
//   - STALE once when the collector has been silent for `stale` of busy hours (it may still be running
//     but blocked, or the service died);
//   - once the rows come back: a "back" message if a STALE alert went out, else a gap message for a
//     closed gap that ended within `recent` (a sleeping laptop cannot alert while asleep, so this is the
//     only way it reports sleep gaps);
//   - per exchange (D-094), while the collector as a whole is not stale: STALE once when one exchange has
//     been silent for `sourceStale` of busy hours, then "back" when its rows return.
func Alerts(r Report, st AlertState, stale, sourceStale, recent time.Duration) ([]string, AlertState) {
	ist := func(t time.Time) string { return t.In(IST).Format("Mon 02 Jan 15:04") }
	newest := r.newest()
	if r.Stale(stale) {
		if newest.IsZero() || st.StaleSinceMs == newest.UnixMilli() {
			return nil, st
		}
		st.StaleSinceMs = newest.UnixMilli()
		return []string{fmt.Sprintf("⚠ stonks collector STALE: no new filings since %s IST (%s of busy hours). Check: systemctl --user status stonks-collector",
			ist(newest), Ago(BusyOverlap(newest, r.Now)))}, st
	}

	var gap string
	for i := len(r.Gaps) - 1; i >= 0; i-- {
		g := r.Gaps[i]
		if !g.To.Before(r.Now) { // ongoing gap, not closed yet (shorter than `stale`)
			continue
		}
		if g.From.UnixMilli() > st.GapFromMs && r.Now.Sub(g.To) <= recent {
			gap = fmt.Sprintf("gap %s -> %s IST, %s of busy hours missed", ist(g.From), ist(g.To), Ago(g.Busy))
			st.GapFromMs = g.From.UnixMilli()
		}
		break
	}
	var msgs []string
	switch {
	case st.StaleSinceMs != 0:
		m := "✓ stonks collector back: new filings again"
		if gap != "" {
			m += "; " + gap
		}
		msgs = append(msgs, m)
		st.StaleSinceMs = 0
	case gap != "":
		msgs = append(msgs, "⚠ stonks collector had a "+gap+" (laptop asleep or WSL stopped?). Most filings in it are lost (D-048).")
	}

	// Per-exchange checks; the state map is copied so the caller's st is never modified.
	next := map[string]int64{}
	for k, v := range st.SourceStaleMs {
		next[k] = v
	}
	for _, src := range Sources {
		last := r.LastSeen[src]
		if r.SourceStale(src, sourceStale) {
			if !last.IsZero() && next[src] == last.UnixMilli() {
				continue // already alerted for this episode
			}
			if last.IsZero() {
				if _, done := next[src]; done {
					continue
				}
				msgs = append(msgs, fmt.Sprintf("⚠ stonks %s feed STALE: no %s filings in the database at all. Check collector.log for %s errors (403 = blocked).", src, src, src))
				next[src] = 0
				continue
			}
			msgs = append(msgs, fmt.Sprintf("⚠ stonks %s feed STALE: no new %s filings since %s IST (%s of busy hours) while the collector is running. Check collector.log for %s errors (403 = blocked).",
				src, src, ist(last), Ago(BusyOverlap(last, r.Now)), src))
			next[src] = last.UnixMilli()
		} else if _, was := next[src]; was {
			msgs = append(msgs, fmt.Sprintf("✓ stonks %s feed back: new %s filings again", src, src))
			delete(next, src)
		}
	}
	st.SourceStaleMs = nil
	if len(next) > 0 {
		st.SourceStaleMs = next
	}
	return msgs, st
}
