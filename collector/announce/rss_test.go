package announce

import (
	"os"
	"testing"
	"time"
)

func TestParseNSERSS(t *testing.T) {
	body, err := os.ReadFile("testdata/nse_rss_sample.xml")
	if err != nil {
		t.Fatal(err)
	}
	rows, bad, err := ParseNSERSS(body)
	if err != nil {
		t.Fatal(err)
	}
	// 7 items: one exact duplicate collapses, one bad date is skipped.
	if len(rows) != 5 || bad != 1 {
		t.Fatalf("rows=%d bad=%d", len(rows), bad)
	}
	a := rows[0]
	if a.Source != "NSE" || a.Company != "Lemon Tree Hotels Limited" || a.Category != "Press Release" ||
		a.AttachmentURL != "https://nsearchives.nseindia.com/corporate/LEMONTREE_03122026231818_Disclosure_ayodhya.pdf" ||
		!a.DisseminatedAt.Equal(time.Date(2026, 12, 3, 23, 18, 44, 0, IST)) ||
		a.Headline == "" || len(a.SourceID) != 4+24 || len(a.Raw) == 0 {
		t.Fatalf("first row: %+v", a)
	}
	// Items with the same (empty) link get different ids.
	if rows[2].SourceID == rows[3].SourceID {
		t.Fatal("empty-link items share an id")
	}
	// The id is stable across parses.
	again, _, _ := ParseNSERSS(body)
	if again[0].SourceID != a.SourceID {
		t.Fatal("id not stable")
	}
}

func TestSymbolFromAttachment(t *testing.T) {
	for link, want := range map[string]string{
		"https://nsearchives.nseindia.com/corporate/LEMONTREE_03122026231818_Disclosure_ayodhya.pdf": "LEMONTREE",
		"https://x/corporate/BLUEWATER2024_03122026231630_1.pdf":                                     "BLUEWATER2024",
		"https://x/corporate/xbrl/REG30_Restructuring_234_WebXMLFile_20261203_223648791.xml":         "",
		"": "",
	} {
		if got := SymbolFromAttachment(link); got != want {
			t.Errorf("%q: got %q want %q", link, got, want)
		}
	}
}
