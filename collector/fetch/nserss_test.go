package fetch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

const equityCSV = `SYMBOL,NAME OF COMPANY, SERIES, DATE OF LISTING, PAID UP VALUE, MARKET LOT, ISIN NUMBER, FACE VALUE
LEMONTREE,Lemon Tree Hotels Limited,EQ,12-APR-2018,10,1,INE970X01018,10
HEROHOUSE,Some Other Name Limited,EQ,01-JAN-2020,10,1,INE000000001,10
AAA,Same Name Limited,EQ,01-JAN-2020,10,1,INE000000002,10
BBB,Same Name Ltd,EQ,01-JAN-2020,10,1,INE000000003,10
`

const smeCSV = `SYMBOL,NAME_OF_COMPANY,SERIES,DATE_OF_LISTING,PAID_UP_VALUE,ISIN_NUMBER,FACE_VALUE,
BFUTIL,BF Utilities Limited,ST,02-Dec-26,10,INE243D01012,10,
`

func TestNSERSSLatest(t *testing.T) {
	rss, err := os.ReadFile("../announce/testdata/nse_rss_sample.xml")
	if err != nil {
		t.Fatal(err)
	}
	var ua, ims string
	rssCalls, eqCalls := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case rssPath:
			rssCalls++
			ua, ims = r.Header.Get("User-Agent"), r.Header.Get("If-Modified-Since")
			if ims == "Thu, 03 Dec 2026 17:53:00 GMT" {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Last-Modified", "Thu, 03 Dec 2026 17:53:00 GMT")
			w.Write(rss)
		case equityPath:
			eqCalls++
			w.Write([]byte(equityCSV))
		case smePath:
			w.Write([]byte(smeCSV))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := New()
	c.NSEArchBase = srv.URL
	c.NSEBase = "http://127.0.0.1:1" // the blocked API must not be used

	rows, err := c.NSELatest(context.Background())
	if err != nil || len(rows) != 5 {
		t.Fatalf("err=%v rows=%d", err, len(rows))
	}
	if strings.Contains(ua, "Mozilla") || ims != "" {
		t.Fatalf("first request: UA %q, If-Modified-Since %q", ua, ims)
	}
	if rows[0].Symbol != "LEMONTREE" || rows[0].ISIN != "INE970X01018" {
		t.Fatalf("name mapping: %+v", rows[0])
	}
	if rows[1].Symbol != "" { // BLUEWATER2024 is not a known symbol
		t.Fatalf("unknown prefix mapped: %q", rows[1].Symbol)
	}
	if rows[2].Symbol != "BFUTIL" { // from the SME list
		t.Fatalf("SME mapping: %+v", rows[2])
	}

	// Unchanged feed: 304, no rows, no error; the equity list is not fetched again.
	rows, err = c.NSELatest(context.Background())
	if err != nil || rows != nil || ims == "" || rssCalls != 2 || eqCalls != 1 {
		t.Fatalf("304 path: err=%v rows=%d ims=%q rss=%d eq=%d", err, len(rows), ims, rssCalls, eqCalls)
	}
}

func TestParseEquityListAmbiguousNames(t *testing.T) {
	byName, bySym, err := ParseEquityList([]byte(equityCSV))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := byName["same name"]; ok {
		t.Fatal("ambiguous name kept")
	}
	if bySym["BBB"].ISIN != "INE000000003" || byName["lemon tree hotels"].Symbol != "LEMONTREE" {
		t.Fatalf("lookup failed: %v %v", bySym["BBB"], byName["lemon tree hotels"])
	}
}
