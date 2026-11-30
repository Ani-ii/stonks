package pricesync

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"stonks/store"
)

const nseCSV = `TradDt,BizDt,Sgmt,Src,FinInstrmTp,FinInstrmId,ISIN,TckrSymb,SctySrs,OpnPric,HghPric,LwPric,ClsPric,LastPric,PrvsClsgPric,TtlTradgVol
2026-10-28,2026-10-28,CM,NSE,STK,1,INE001A01036,ACME,EQ,110.00,113.00,109.50,112.00,112.00,100.00,3000
`
const bseCSV = `TradDt,BizDt,Sgmt,Src,FinInstrmTp,FinInstrmId,ISIN,TckrSymb,SctySrs,OpnPric,HghPric,LwPric,ClsPric,TtlTradgVol
28-Oct-2026,28-Oct-2026,CM,BSE,STK,532540,INE467B01029,TCS,A,200.5,210,199,205,12345
`
const idxCSV = `Index Name,Index Date,Open Index Value,High Index Value,Low Index Value,Closing Index Value,Points Change,Change(%),Volume
Nifty 50,28-10-2026,24000.10,24100.00,23900.50,24050.25,50.15,0.21,250000000
`

func zipOf(t *testing.T, name, content string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte(content))
	zw.Close()
	return buf.Bytes()
}

// Files exist for Wed 28 Oct only. 27 Oct: NSE and index answer 404, BSE answers a web page (as it really does).
func TestFetchThenFindBars(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		p := r.URL.Path
		switch {
		case strings.Contains(p, "20261028_F_0000.csv.zip"):
			w.Write(zipOf(t, "x.csv", nseCSV))
		case strings.Contains(p, "ind_close_all_28102026"):
			w.Write([]byte(idxCSV))
		case strings.Contains(p, "BhavCopy_BSE_CM_0_0_0_20261028"):
			w.Write([]byte(bseCSV))
		case strings.Contains(p, "BhavCopy_BSE"):
			w.Write([]byte("<!DOCTYPE html><html><body>no file</body></html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "p.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ev := store.NewEval(db)
	ctx := context.Background()
	if err := ev.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}

	ist := time.FixedZone("IST", 5*3600+30*60)
	from := time.Date(2026, 10, 27, 0, 0, 0, 0, ist)
	to := time.Date(2026, 10, 28, 0, 0, 0, 0, ist)
	today := time.Date(2026, 10, 30, 0, 0, 0, 0, ist)
	o := Options{IndexName: "Nifty 50", UseBSE: true, NSEBase: srv.URL, BSEBase: srv.URL}

	got, err := Fetch(ctx, ev, from, to, today, o)
	if err != nil || got["NSE"] != 1 || got["IDX"] != 1 || got["BSE"] != 1 {
		t.Fatalf("fetch: %v %v", got, err)
	}
	for _, src := range []string{"NSE", "IDX", "BSE"} {
		for _, d := range []string{"2026-10-27", "2026-10-28"} {
			if has, _ := ev.HasDay(ctx, src, d); !has {
				t.Fatalf("%s %s not recorded", src, d)
			}
		}
	}
	// Second run downloads nothing: every day is already recorded.
	before := hits.Load()
	if got, err = Fetch(ctx, ev, from, to, today, o); err != nil || len(got) != 0 || hits.Load() != before {
		t.Fatalf("second fetch: %v %v, %d new requests", got, err, hits.Load()-before)
	}

	look := func(source, symbol, scrip, isin, wantSrc string) {
		t.Helper()
		bars, src, err := FindBars(ctx, ev, source, symbol, scrip, isin, "2026-10-01", "2026-10-31")
		if err != nil || src != wantSrc || (wantSrc != "" && len(bars) != 1) {
			t.Fatalf("FindBars(%s %s %s %s): src %q bars %d err %v", source, symbol, scrip, isin, src, len(bars), err)
		}
	}
	look("NSE", "ACME", "", "", "NSE")
	look("BSE", "", "532540", "", "BSE")
	look("BSE", "", "", "INE001A01036", "NSE") // BSE row without code found through NSE by ISIN
	look("NSE", "NOPE", "", "", "")
}
