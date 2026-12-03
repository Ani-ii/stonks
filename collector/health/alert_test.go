package health

import (
	"strings"
	"testing"
	"time"
)

func report(now time.Time, last time.Time, gaps ...Gap) Report {
	return Report{Now: now, LastSeen: map[string]time.Time{"NSE": last, "BSE": last}, Gaps: gaps}
}

func TestAlertsStaleOnceThenBack(t *testing.T) {
	last := ist(2026, 12, 2, 10, 0) // Wednesday
	st := AlertState{}

	// 20 min of busy-hours silence: STALE, once.
	now := ist(2026, 12, 2, 10, 20)
	ongoing := Gap{From: last, To: now, Busy: 20 * time.Minute}
	msgs, st := Alerts(report(now, last, ongoing), st, 15*time.Minute, time.Hour, 6*time.Hour)
	if len(msgs) != 1 || !strings.Contains(msgs[0], "STALE") {
		t.Fatalf("want one STALE alert, got %q", msgs)
	}
	now = now.Add(10 * time.Minute)
	if msgs, st = Alerts(report(now, last, Gap{From: last, To: now, Busy: 30 * time.Minute}), st, 15*time.Minute, time.Hour, 6*time.Hour); len(msgs) != 0 {
		t.Fatalf("repeat STALE alert: %q", msgs)
	}

	// Rows again at 11:00: one "back" message that names the closed gap.
	back := ist(2026, 12, 2, 11, 0)
	now = ist(2026, 12, 2, 11, 5)
	msgs, st = Alerts(report(now, back, Gap{From: last, To: back, Busy: time.Hour}), st, 15*time.Minute, time.Hour, 6*time.Hour)
	if len(msgs) != 1 || !strings.Contains(msgs[0], "back") || !strings.Contains(msgs[0], "1h") {
		t.Fatalf("want one back message with the gap, got %q", msgs)
	}
	if msgs, _ = Alerts(report(now.Add(5*time.Minute), back, Gap{From: last, To: back, Busy: time.Hour}), st, 15*time.Minute, time.Hour, 6*time.Hour); len(msgs) != 0 {
		t.Fatalf("gap reported twice: %q", msgs)
	}
}

func TestAlertsSleepGapReportedOnWake(t *testing.T) {
	// The 1 Dec case: laptop asleep 01:27-21:20, no STALE alert was possible.
	from, to := ist(2026, 12, 1, 1, 27), ist(2026, 12, 1, 21, 20)
	g := Gap{From: from, To: to, Busy: 12 * time.Hour}
	now := ist(2026, 12, 1, 21, 30)
	msgs, st := Alerts(report(now, now.Add(-time.Minute), g), AlertState{}, 15*time.Minute, time.Hour, 6*time.Hour)
	if len(msgs) != 1 || !strings.Contains(msgs[0], "had a gap") || !strings.Contains(msgs[0], "12h") {
		t.Fatalf("want one gap message, got %q", msgs)
	}
	if msgs, _ = Alerts(report(now.Add(10*time.Minute), now, g), st, 15*time.Minute, time.Hour, 6*time.Hour); len(msgs) != 0 {
		t.Fatalf("gap reported twice: %q", msgs)
	}
	// An old gap (ended long ago) is not reported on a fresh state file.
	if msgs, _ = Alerts(report(to.Add(7*time.Hour), to.Add(7*time.Hour), g), AlertState{}, 15*time.Minute, time.Hour, 6*time.Hour); len(msgs) != 0 {
		t.Fatalf("old gap reported: %q", msgs)
	}
}

func TestAlertsQuietOutsideBusyHours(t *testing.T) {
	last := ist(2026, 12, 2, 22, 0)
	now := ist(2026, 12, 3, 8, 30) // 10.5 h of silence, all at night
	if msgs, _ := Alerts(report(now, last), AlertState{}, 15*time.Minute, time.Hour, 6*time.Hour); len(msgs) != 0 {
		t.Fatalf("night silence alerted: %q", msgs)
	}
}

func TestAlertsSourceStaleOnceThenBack(t *testing.T) {
	nseLast := ist(2026, 12, 2, 10, 0) // Wednesday
	rep := func(now, bse time.Time, nse time.Time) Report {
		return Report{Now: now, LastSeen: map[string]time.Time{"NSE": nse, "BSE": bse}}
	}
	st := AlertState{}

	// 45 min of NSE silence while BSE delivers: below the 1 h threshold, nothing.
	now := ist(2026, 12, 2, 10, 45)
	if msgs, _ := Alerts(rep(now, now, nseLast), st, 15*time.Minute, time.Hour, 6*time.Hour); len(msgs) != 0 {
		t.Fatalf("alert below threshold: %q", msgs)
	}
	// 70 min: one NSE STALE alert, not repeated.
	now = ist(2026, 12, 2, 11, 10)
	msgs, st := Alerts(rep(now, now, nseLast), st, 15*time.Minute, time.Hour, 6*time.Hour)
	if len(msgs) != 1 || !strings.Contains(msgs[0], "NSE feed STALE") {
		t.Fatalf("want one NSE STALE alert, got %q", msgs)
	}
	if msgs, st = Alerts(rep(now.Add(10*time.Minute), now, nseLast), st, 15*time.Minute, time.Hour, 6*time.Hour); len(msgs) != 0 {
		t.Fatalf("repeat NSE STALE alert: %q", msgs)
	}
	// Collector-wide STALE takes over; the NSE state is kept, nothing NSE-specific is sent.
	later := now.Add(30 * time.Minute)
	msgs, st = Alerts(rep(later, now, nseLast), st, 15*time.Minute, time.Hour, 6*time.Hour)
	if len(msgs) != 1 || !strings.Contains(msgs[0], "collector STALE") || st.SourceStaleMs["NSE"] != nseLast.UnixMilli() {
		t.Fatalf("want collector STALE only and NSE state kept, got %q %+v", msgs, st)
	}
	// Both back: collector back + NSE back.
	back := ist(2026, 12, 2, 12, 0)
	msgs, st = Alerts(rep(back, back, back), st, 15*time.Minute, time.Hour, 6*time.Hour)
	if len(msgs) != 2 || !strings.Contains(msgs[0], "collector back") || !strings.Contains(msgs[1], "NSE feed back") {
		t.Fatalf("want collector back + NSE back, got %q", msgs)
	}
	if st.SourceStaleMs != nil {
		t.Fatalf("state not cleared: %+v", st)
	}
}

func TestAlertsSourceNeverSeen(t *testing.T) {
	now := ist(2026, 12, 2, 11, 0)
	r := Report{Now: now, LastSeen: map[string]time.Time{"BSE": now}}
	msgs, st := Alerts(r, AlertState{}, 15*time.Minute, time.Hour, 6*time.Hour)
	if len(msgs) != 1 || !strings.Contains(msgs[0], "no NSE filings in the database at all") {
		t.Fatalf("want one never-seen alert, got %q", msgs)
	}
	if msgs, _ = Alerts(r, st, 15*time.Minute, time.Hour, 6*time.Hour); len(msgs) != 0 {
		t.Fatalf("repeat never-seen alert: %q", msgs)
	}
}
