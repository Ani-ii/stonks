package upstox

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Bodies trimmed from real responses (9 Dec 2026).
const quoteBody = `{"status":"success","data":{"NSE_EQ:AXISBANK":{"ohlc":{"open":1448.9,"high":1457.2,"low":1427.0,"close":1427.0},"timestamp":"2026-12-09T00:55:25.047+05:30","instrument_token":"NSE_EQ|INE238A01034","symbol":"AXISBANK","last_price":1427.0,"volume":6927421,"net_change":-27.0,"last_trade_time":"1796725511977"}}}`
const candleBody = `{"status":"success","data":{"candles":[["2026-12-07T15:35:00+05:30",1442.3,1454.0,1442.3,1454.0,220134,0],["2026-12-07T15:30:00+05:30",1440.0,1443.0,1439.0,1442.3,1000,0]]}}`

func TestClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/v2/market-quote/quotes"):
			if strings.Contains(r.URL.RawQuery, "BSE_EQ") {
				w.Write([]byte(`{"status":"success","data":{}}`))
				return
			}
			w.Write([]byte(quoteBody))
		case strings.HasPrefix(r.URL.Path, "/v3/historical-candle/"):
			w.Write([]byte(candleBody))
		}
	}))
	defer srv.Close()
	c := New("tok")
	c.BaseURL = srv.URL
	q, err := c.QuoteISIN(context.Background(), "INE238A01034")
	if err != nil || q.Last != 1427 || q.PrevClose != 1454 || q.Key != "NSE_EQ|INE238A01034" || q.TradeTime.IsZero() {
		t.Fatalf("quote %+v err %v", q, err)
	}
	if p := q.ChangePct(); p > -1.85 || p < -1.86 {
		t.Errorf("change %.3f", p)
	}
	if _, err := c.Quote(context.Background(), "BSE_EQ|X"); !errors.Is(err, ErrNoData) {
		t.Errorf("empty data: want ErrNoData, got %v", err)
	}
	cs, err := c.Intraday(context.Background(), "NSE_EQ|INE238A01034", 5)
	if err != nil || len(cs) != 2 || cs[0].Close != 1442.3 || cs[1].Close != 1454 || cs[0].Volume != 1000 {
		t.Fatalf("candles must be oldest first: %+v %v", cs, err)
	}
	bad := New("wrong")
	bad.BaseURL = srv.URL
	if _, err := bad.Quote(context.Background(), "NSE_EQ|X"); err == nil || strings.Contains(err.Error(), "wrong") {
		t.Errorf("401 error must not leak the token: %v", err)
	}
}
