// Package upstox reads live and intraday market data from the Upstox API with a read-only Analytics Token
// (D-101; `UPSTOX_ANALYTICS_TOKEN` in ~/.stonks.env, 1-year validity, GET endpoints only, cannot trade).
// Formats verified with real calls on 9 Dec 2026: instrument keys are "NSE_EQ|<ISIN>" / "BSE_EQ|<ISIN>";
// candles are [time, open, high, low, close, volume, oi], newest first.
package upstox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var IST = time.FixedZone("IST", 5*3600+1800)

// Nifty50 is the Nifty 50 index key (D-104, D-108).
const Nifty50 = "NSE_INDEX|Nifty 50"

// ErrNoData means Upstox answered but has nothing for the instrument (unknown key, not traded).
var ErrNoData = errors.New("upstox: no data for instrument")

type Client struct {
	Token   string
	BaseURL string // default https://api.upstox.com
	HTTP    *http.Client
}

func New(token string) *Client {
	return &Client{Token: token, BaseURL: "https://api.upstox.com", HTTP: &http.Client{Timeout: 15 * time.Second}}
}

// Keys returns the instrument keys to try for an ISIN, NSE first (deeper market); "" ISIN gives none.
func Keys(isin string) []string {
	isin = strings.TrimSpace(isin)
	if isin == "" {
		return nil
	}
	return []string{"NSE_EQ|" + isin, "BSE_EQ|" + isin}
}

// Quote is a live quote. PrevClose is the previous session's close (last price minus net change).
type Quote struct {
	Key       string
	Symbol    string
	Last      float64
	PrevClose float64
	Open      float64
	High      float64
	Low       float64
	TradeTime time.Time // time of the last trade; zero when Upstox did not say
}

// ChangePct is the move since the previous close, in percent.
func (q Quote) ChangePct() float64 {
	if q.PrevClose <= 0 {
		return 0
	}
	return (q.Last/q.PrevClose - 1) * 100
}

type Candle struct {
	T                      time.Time
	Open, High, Low, Close float64
	Volume                 int64
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(c.BaseURL, "/")+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return errors.New(strings.ReplaceAll(err.Error(), c.Token, "***"))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		msg := string(raw)
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return fmt.Errorf("upstox http %d: %s", resp.StatusCode, strings.ReplaceAll(msg, c.Token, "***"))
	}
	return json.Unmarshal(raw, out)
}

// Quote returns the live quote for one instrument key (v2 full quote: it carries the last trade time).
func (c *Client) Quote(ctx context.Context, key string) (Quote, error) {
	var r struct {
		Data map[string]struct {
			OHLC struct {
				Open, High, Low float64
			} `json:"ohlc"`
			InstrumentToken string  `json:"instrument_token"`
			Symbol          string  `json:"symbol"`
			LastPrice       float64 `json:"last_price"`
			NetChange       float64 `json:"net_change"`
			LastTradeTime   string  `json:"last_trade_time"`
		} `json:"data"`
	}
	if err := c.get(ctx, "/v2/market-quote/quotes?instrument_key="+url.QueryEscape(key), &r); err != nil {
		return Quote{}, err
	}
	for _, d := range r.Data { // the map key is "NSE_EQ:SYMBOL", not the instrument key
		if d.LastPrice <= 0 {
			continue
		}
		q := Quote{Key: key, Symbol: d.Symbol, Last: d.LastPrice, PrevClose: d.LastPrice - d.NetChange,
			Open: d.OHLC.Open, High: d.OHLC.High, Low: d.OHLC.Low}
		if ms, err := strconv.ParseInt(d.LastTradeTime, 10, 64); err == nil && ms > 0 {
			q.TradeTime = time.UnixMilli(ms)
		}
		return q, nil
	}
	return Quote{}, ErrNoData
}

// QuoteISIN tries the NSE then the BSE key of an ISIN.
func (c *Client) QuoteISIN(ctx context.Context, isin string) (Quote, error) {
	err := ErrNoData
	for _, k := range Keys(isin) {
		var q Quote
		if q, err = c.Quote(ctx, k); err == nil {
			return q, nil
		}
	}
	return Quote{}, err
}

// Intraday returns today's candles of the given minutes (1-300), oldest first.
func (c *Client) Intraday(ctx context.Context, key string, minutes int) ([]Candle, error) {
	return c.candles(ctx, fmt.Sprintf("/v3/historical-candle/intraday/%s/minutes/%d", url.PathEscape(key), minutes))
}

// Minutes returns candles of a past day range (from..to, YYYY-MM-DD, inclusive), oldest first. Upstox
// publishes a session here only after that day ends (on 9 Dec 00:55 IST the 8 Dec session was not there yet).
func (c *Client) Minutes(ctx context.Context, key string, minutes int, from, to string) ([]Candle, error) {
	return c.candles(ctx, fmt.Sprintf("/v3/historical-candle/%s/minutes/%d/%s/%s", url.PathEscape(key), minutes, to, from))
}

// Daily returns daily candles from..to (YYYY-MM-DD, inclusive), oldest first. The current session is not
// included until the day is over.
func (c *Client) Daily(ctx context.Context, key, from, to string) ([]Candle, error) {
	return c.candles(ctx, fmt.Sprintf("/v3/historical-candle/%s/days/1/%s/%s", url.PathEscape(key), to, from))
}

func (c *Client) candles(ctx context.Context, path string) ([]Candle, error) {
	var r struct {
		Data struct {
			Candles [][]json.RawMessage `json:"candles"`
		} `json:"data"`
	}
	if err := c.get(ctx, path, &r); err != nil {
		return nil, err
	}
	out := make([]Candle, 0, len(r.Data.Candles))
	for _, row := range r.Data.Candles {
		if len(row) < 6 {
			continue
		}
		var ts string
		var v [5]float64
		if json.Unmarshal(row[0], &ts) != nil {
			continue
		}
		t, err := time.Parse(time.RFC3339, ts)
		if err != nil {
			continue
		}
		ok := true
		for i := 0; i < 5; i++ {
			if json.Unmarshal(row[i+1], &v[i]) != nil {
				ok = false
			}
		}
		if !ok {
			continue
		}
		out = append(out, Candle{T: t, Open: v[0], High: v[1], Low: v[2], Close: v[3], Volume: int64(v[4])})
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 { // newest first -> oldest first
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}
