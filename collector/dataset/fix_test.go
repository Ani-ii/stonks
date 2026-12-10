package dataset

import (
	"encoding/json"
	"testing"
	"time"

	"stonks/evaluator"
)

func TestFixPreMove(t *testing.T) {
	filed := time.Date(2026, 12, 1, 16, 0, 0, 0, IST)
	f := Features{Version: 1, Direction: "up", TextChars: 7}
	f.setPreMove([]evaluator.Bar{{Date: "2026-11-27", Close: 1814}, {Date: "2026-11-30", Close: 950}}, filed)
	old, _ := json.Marshal(f)

	// 1 Dec is known now but was not used then: it must stay out.
	good := []evaluator.Bar{{Date: "2026-11-27", Close: 907}, {Date: "2026-11-30", Close: 950}, {Date: "2026-12-01", Close: 2000}}
	js, changed, err := FixPreMove(string(old), good, filed)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	var g Features
	if err := json.Unmarshal([]byte(js), &g); err != nil {
		t.Fatal(err)
	}
	if g.PreAsOf != "2026-11-30" || *g.Pre1DPct != round((950.0/907-1)*100) || g.Direction != "up" || g.TextChars != 7 {
		t.Errorf("%+v 1d %v", g, *g.Pre1DPct)
	}
	if _, changed, _ = FixPreMove(js, good, filed); changed {
		t.Error("a second run must change nothing")
	}
	// The day the row used is missing in the new bars: leave the row alone.
	if same, changed, _ := FixPreMove(string(old), good[:1], filed); changed || same != string(old) {
		t.Error("row without its as-of day must stay")
	}
}
