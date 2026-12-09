package upstox

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// InstrumentsURL is Upstox's public instrument list per exchange (gzipped JSON array, no token needed,
// refreshed daily by Upstox). Checked 9 Dec 2026: NSE ~2.2 MB (9,955 NSE_EQ rows), BSE ~0.9 MB (12,939
// BSE_EQ rows); in BSE_EQ rows exchange_token is the BSE scrip code (e.g. RCC Cements 531825).
const InstrumentsURL = "https://assets.upstox.com/market-quote/instruments/exchange/%s.json.gz"

// Instrument is a cash-market (NSE_EQ / BSE_EQ) row of the instrument list. Code is what our filings carry:
// the NSE trading symbol, or the BSE scrip code.
type Instrument struct {
	Code   string
	ISIN   string
	Symbol string
	Name   string
}

// minInstruments guards against a truncated or changed list: refreshing with fewer rows is refused.
const minInstruments = 1000

// FetchInstruments downloads the list of exchange "NSE" or "BSE" and returns its cash-market rows.
func FetchInstruments(ctx context.Context, hc *http.Client, exchange string) ([]Instrument, error) {
	if exchange != "NSE" && exchange != "BSE" {
		return nil, fmt.Errorf("instruments: unknown exchange %q", exchange)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf(InstrumentsURL, exchange), nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("instruments %s: http %d", exchange, resp.StatusCode)
	}
	zr, err := gzip.NewReader(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("instruments %s: %v", exchange, err)
	}
	defer zr.Close()
	list, err := ParseInstruments(io.LimitReader(zr, 512<<20), exchange)
	if err != nil {
		return nil, err
	}
	if len(list) < minInstruments {
		return nil, fmt.Errorf("instruments %s: only %d cash-market rows, refusing", exchange, len(list))
	}
	return list, nil
}

// ParseInstruments reads the JSON array one element at a time (the NSE list is ~42 MB unpacked; the VM has
// 1 GB) and keeps the <exchange>_EQ rows with an ISIN and a code.
func ParseInstruments(r io.Reader, exchange string) ([]Instrument, error) {
	dec := json.NewDecoder(r)
	if t, err := dec.Token(); err != nil || t != json.Delim('[') {
		return nil, fmt.Errorf("instruments %s: not a JSON array (%v)", exchange, err)
	}
	segment := exchange + "_EQ"
	var out []Instrument
	for dec.More() {
		var row struct {
			Segment       string `json:"segment"`
			Name          string `json:"name"`
			ISIN          string `json:"isin"`
			ExchangeToken string `json:"exchange_token"`
			TradingSymbol string `json:"trading_symbol"`
		}
		if err := dec.Decode(&row); err != nil {
			return nil, fmt.Errorf("instruments %s: %v", exchange, err)
		}
		if row.Segment != segment || strings.TrimSpace(row.ISIN) == "" {
			continue
		}
		in := Instrument{ISIN: strings.TrimSpace(row.ISIN), Symbol: strings.TrimSpace(row.TradingSymbol), Name: row.Name}
		if exchange == "NSE" {
			in.Code = in.Symbol
		} else {
			in.Code = strings.TrimSpace(row.ExchangeToken)
		}
		if in.Code != "" {
			out = append(out, in)
		}
	}
	return out, nil
}

// RefreshInstruments downloads the NSE and BSE lists and saves each (save replaces one exchange's rows).
// It goes on with the other exchange when one fails and returns the rows saved per exchange.
func RefreshInstruments(ctx context.Context, hc *http.Client, save func(exchange string, list []Instrument) error) (map[string]int, error) {
	got := map[string]int{}
	var errs []string
	for _, ex := range []string{"NSE", "BSE"} {
		list, err := FetchInstruments(ctx, hc, ex)
		if err == nil {
			err = save(ex, list)
		}
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		got[ex] = len(list)
	}
	if len(errs) > 0 {
		return got, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return got, nil
}
