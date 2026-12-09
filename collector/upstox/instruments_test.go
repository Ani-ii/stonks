package upstox

import (
	"strings"
	"testing"
)

// Rows shaped like the real list (9 Dec 2026): only <exchange>_EQ rows with an ISIN are kept; NSE is keyed
// by trading symbol, BSE by exchange_token (the scrip code).
func TestParseInstruments(t *testing.T) {
	nse := `[
 {"segment":"NSE_EQ","name":"TECH MAHINDRA LIMITED","exchange":"NSE","isin":"INE669C01036","instrument_type":"EQ","instrument_key":"NSE_EQ|INE669C01036","exchange_token":"13538","trading_symbol":"TECHM"},
 {"segment":"NSE_FO","name":"TECHM FUT","exchange":"NSE","isin":"","instrument_key":"NSE_FO|1","exchange_token":"1","trading_symbol":"TECHM FUT 30 DEC 26"},
 {"segment":"NSE_EQ","name":"NO ISIN","exchange":"NSE","isin":"","exchange_token":"2","trading_symbol":"NOISIN"}
]`
	got, err := ParseInstruments(strings.NewReader(nse), "NSE")
	if err != nil || len(got) != 1 || got[0].Code != "TECHM" || got[0].ISIN != "INE669C01036" {
		t.Fatalf("NSE %+v %v", got, err)
	}
	bse := `[{"segment":"BSE_EQ","name":"RCC CEMENTS LTD.","exchange":"BSE","isin":"INE335N01015","instrument_type":"X","exchange_token":"531825","trading_symbol":"RCCEMEN"}]`
	got, err = ParseInstruments(strings.NewReader(bse), "BSE")
	if err != nil || len(got) != 1 || got[0].Code != "531825" || got[0].Symbol != "RCCEMEN" {
		t.Fatalf("BSE %+v %v", got, err)
	}
	if _, err := ParseInstruments(strings.NewReader(`{"error":"x"}`), "NSE"); err == nil {
		t.Error("an object instead of the array must fail")
	}
	if _, err := ParseInstruments(strings.NewReader(`[{"segment":"NSE_EQ",`), "NSE"); err == nil {
		t.Error("a truncated file must fail")
	}
}
