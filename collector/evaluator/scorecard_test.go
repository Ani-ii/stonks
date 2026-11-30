package evaluator

import "testing"

func f(v float64) *float64 { return &v }

func row(id int64, company, entry string, pub int64, dir, label string) ScoredRow {
	return ScoredRow{SignalID: id, CompanyKey: company, EntryDate: entry, PublishedMs: pub, Status: StatusOK,
		Bucket: BucketAfterClose, Direction: dir, Label: label, Hit: dir == label, ExitReason: "no_trade"}
}

func TestDedupeKeepsEarliestThenLowestID(t *testing.T) {
	rows := []ScoredRow{
		row(5, "triumph", "2026-10-28", 200, "NEUTRAL", "UP"),
		row(3, "triumph", "2026-10-28", 100, "NEUTRAL", "UP"), // earliest: kept
		row(9, "acme", "2026-10-28", 50, "UP", "UP"),
		row(8, "acme", "2026-10-28", 50, "DOWN", "UP"),         // same time, lower id: kept
		row(4, "triumph", "2026-10-29", 300, "UP", "UP"),       // other entry day: separate event
		{SignalID: 7, Status: StatusNoPrices, Direction: "UP"}, // no entry date: passes through
	}
	kept, dropped, disagree := Dedupe(rows)
	if dropped != 2 || disagree != 1 || len(kept) != 4 {
		t.Fatalf("dropped %d disagree %d kept %d", dropped, disagree, len(kept))
	}
	ids := map[int64]bool{}
	for _, r := range kept {
		ids[r.SignalID] = true
	}
	for _, id := range []int64{3, 8, 4, 7} {
		if !ids[id] {
			t.Fatalf("expected signal %d kept, kept=%v", id, ids)
		}
	}
	// Deterministic: reversed input gives the same choice.
	rev := make([]ScoredRow, len(rows))
	for i := range rows {
		rev[len(rows)-1-i] = rows[i]
	}
	kept2, _, _ := Dedupe(rev)
	for _, r := range kept2 {
		if !ids[r.SignalID] {
			t.Fatalf("reversed input kept %d", r.SignalID)
		}
	}
}

func TestProfitBaseline(t *testing.T) {
	cases := []struct {
		cur, ya *float64
		want    string
	}{
		{f(10), f(5), "UP"}, {f(-23.44), f(-6.59), "DOWN"}, {f(5), f(-7.18), "UP"},
		{f(5), f(5), "NEUTRAL"}, {nil, f(5), "NEUTRAL"}, {f(5), nil, "NEUTRAL"},
	}
	for _, c := range cases {
		if got := ProfitBaseline(ScoredRow{ProfitCurrent: c.cur, ProfitYearAgo: c.ya}); got != c.want {
			t.Errorf("%v %v: got %s want %s", c.cur, c.ya, got, c.want)
		}
	}
}

func TestBuildCardSplitsExcludesAndAlignsBaselines(t *testing.T) {
	res1 := row(1, "pg", "2026-10-28", 1, "UP", "UP")
	res1.IsResults, res1.ProfitCurrent, res1.ProfitYearAgo = true, f(1366.51), f(275.98)
	res1.ExitReason, res1.TradePct = "target", 2.2

	res2 := row(2, "concord", "2026-10-28", 2, "UP", "DOWN")
	res2.IsResults, res2.ProfitCurrent, res2.ProfitYearAgo = true, f(100), f(80)
	res2.ExitReason, res2.TradePct = "stop", -1.8
	res2.Flags = []string{"revenue_unverified"} // soft: stays in

	rej := row(3, "panth", "2026-10-28", 3, "NEUTRAL", "UP")
	rej.IsResults, rej.ProfitCurrent, rej.ProfitYearAgo = true, f(11959.3), f(-5.79)
	rej.Flags = []string{"figure_not_in_text"} // rejected: excluded and counted

	non := row(4, "railtel", "2026-10-28", 4, "UP", "NEUTRAL")
	ill := row(5, "ashish", "2026-10-28", 5, "UP", "NEUTRAL")
	ill.Status = StatusIlliquid
	dup := row(6, "railtel", "2026-10-28", 9, "DOWN", "NEUTRAL") // later duplicate of 4

	c := BuildCard([]ScoredRow{res1, res2, rej, non, ill, dup})
	if c.Total != 6 || c.Duplicates != 1 || c.DupDisagree != 1 {
		t.Fatalf("total/dupes: %+v", c)
	}
	if c.Status[StatusOK] != 4 || c.Status[StatusIlliquid] != 1 {
		t.Fatalf("status: %v", c.Status)
	}
	if c.Excluded["figure_not_in_text"] != 1 || len(c.Excluded) != 1 || c.SoftFlags["revenue_unverified"] != 1 {
		t.Fatalf("excluded %v soft %v", c.Excluded, c.SoftFlags)
	}
	all, res, nonRes := c.Groups[0], c.Groups[1], c.Groups[2]
	if all.N != 3 || all.Hits != 1 || all.Labels["UP"] != 1 || all.Labels["DOWN"] != 1 || all.Labels["NEUTRAL"] != 1 {
		t.Fatalf("all: %+v", all)
	}
	// Profit baseline on the same 3 rows: pg UP=UP hit, concord UP vs DOWN miss, railtel NEUTRAL=NEUTRAL hit.
	if all.ProfitHits != 2 || all.ProfitN != 2 {
		t.Fatalf("profit baseline all: hits %d n %d", all.ProfitHits, all.ProfitN)
	}
	if res.N != 2 || res.Hits != 1 || res.ProfitHits != 1 || nonRes.N != 1 || nonRes.Hits != 0 {
		t.Fatalf("split: res %+v non %+v", res, nonRes)
	}
	if len(res.ByDir) != 1 || res.ByDir[0].Trades != 2 || res.ByDir[0].Wins != 1 || !near(res.ByDir[0].AvgTradePct(), 0.2) {
		t.Fatalf("res by dir: %+v", res.ByDir)
	}
	if len(c.Groups) != 4 || c.Groups[3].Name != "bucket after_close" || c.Groups[3].N != 3 {
		t.Fatalf("bucket groups: %+v", c.Groups)
	}
}
