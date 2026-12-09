package main

import (
	"context"
	"database/sql"
	"encoding/csv"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"stonks/dataset"
	"stonks/store"
)

func TestExport(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st := store.New(db)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO announcements (id, source, source_id, disseminated_ms, first_seen_ms, raw_json) VALUES (1,'NSE','x',1,1,'{}');
 INSERT INTO signals (id, announcement_id, model, direction, confidence, materiality, reason, created_ms) VALUES (7,1,'m','up',0.8,'high','r',1)`); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveFeatures(ctx, 7, 1, `{"v":1,"source":"NSE","alert_gate":true,"pre_1d_pct":null,"confidence":0.8}`, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	nifty := 0.5
	if err := st.SaveLabel(ctx, 7, store.MLLabel{Status: store.LabelOK, Entry: 100, LongPct: 1, ShortPct: -1.6, ClosePct: 1.3, NiftyPct: &nifty}, time.Now()); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "d.csv")
	if n, err := export(ctx, st, out); err != nil || n != 1 {
		t.Fatalf("export %d %v", n, err)
	}
	f, _ := os.Open(out)
	defer f.Close()
	recs, err := csv.NewReader(f).ReadAll()
	if err != nil || len(recs) != 2 {
		t.Fatalf("csv %v %v", recs, err)
	}
	col := map[string]string{}
	for i, h := range recs[0] {
		col[h] = recs[1][i]
	}
	if len(recs[0]) != 2+len(dataset.Columns())+10 || col["signal_id"] != "7" || col["source"] != "NSE" || col["alert_gate"] != "1" ||
		col["pre_1d_pct"] != "" || col["confidence"] != "0.8" || col["excess_pct"] != "0.8000" || col["short_pct"] != "-1.6000" {
		t.Errorf("row %v", col)
	}
}
