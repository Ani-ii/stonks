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
//     only way it reports sleep gaps).
func Alerts(r Report, st AlertState, stale, recent time.Duration) ([]string, AlertState) {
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
	return msgs, st
}
