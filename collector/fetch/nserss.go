package fetch

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"stonks/announce"
	"stonks/match"
)

// NSE's public RSS feed and equity list live on the archive host, which is meant for downloads and is
// not behind the bot protection that has blocked www.nseindia.com/api since 3 Dec 2026 (U-27, D-096).
// These requests identify themselves honestly instead of imitating a browser.
const (
	NSEArchiveBase = "https://nsearchives.nseindia.com"
	rssPath        = "/content/RSS/Online_announcements.xml"
	equityPath     = "/content/equities/EQUITY_L.csv"
	smePath        = "/emerge/corporates/content/SME_EQUITY_L.csv" // SME board (header uses underscores)
	honestUA       = "stonks-collector/1.0 (RSS reader)"
)

// Equity is one row of NSE's equity list.
type Equity struct{ Symbol, ISIN string }

type nseRSS struct {
	mu       sync.Mutex
	lastMod  string            // Last-Modified of the last 200 answer, sent back as If-Modified-Since
	byName   map[string]Equity // match.NormalizeCompany(name) -> equity; ambiguous names left out
	symbols  map[string]Equity
	loadedAt time.Time
	retryAt  time.Time
}

func (c *Client) archGet(ctx context.Context, path, ifModSince string) ([]byte, http.Header, int, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", c.NSEArchBase+path, nil)
	if err != nil {
		return nil, nil, 0, err
	}
	req.Header.Set("User-Agent", honestUA)
	if ifModSince != "" {
		req.Header.Set("If-Modified-Since", ifModSince)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, 0, err
	}
	if resp.StatusCode == http.StatusNotModified {
		return nil, resp.Header, resp.StatusCode, nil
	}
	if resp.StatusCode != http.StatusOK {
		s := strings.Join(strings.Fields(string(body)), " ")
		if len(s) > 120 {
			s = s[:120]
		}
		return nil, resp.Header, resp.StatusCode, &StatusError{Code: resp.StatusCode, Snippet: s}
	}
	return body, resp.Header, resp.StatusCode, nil
}

// ParseEquityList reads NSE equity lists: EQUITY_L.csv (header "SYMBOL,NAME OF COMPANY, SERIES, ...,
// ISIN NUMBER, ...") and SME_EQUITY_L.csv (same columns with underscores). Several lists are merged; names
// that map to two different symbols are left out of byName.
func ParseEquityList(bodies ...[]byte) (byName, bySymbol map[string]Equity, err error) {
	byName, bySymbol = map[string]Equity{}, map[string]Equity{}
	ambiguous := map[string]bool{}
	for _, body := range bodies {
		if err := parseEquityCSV(body, byName, bySymbol, ambiguous); err != nil {
			return nil, nil, err
		}
	}
	for k := range ambiguous {
		delete(byName, k)
	}
	return byName, bySymbol, nil
}

func parseEquityCSV(body []byte, byName, bySymbol map[string]Equity, ambiguous map[string]bool) error {
	r := csv.NewReader(bytes.NewReader(body))
	r.FieldsPerRecord = -1
	recs, err := r.ReadAll()
	if err != nil || len(recs) < 2 {
		return fmt.Errorf("equity list: %v (%d rows)", err, len(recs))
	}
	col := map[string]int{}
	for i, h := range recs[0] {
		col[strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(h), "_", " "))] = i
	}
	si, ok1 := col["SYMBOL"]
	ni, ok2 := col["NAME OF COMPANY"]
	ii, ok3 := col["ISIN NUMBER"]
	if !ok1 || !ok2 || !ok3 {
		return fmt.Errorf("equity list: unexpected header %q", recs[0])
	}
	for _, rec := range recs[1:] {
		if len(rec) <= si || len(rec) <= ni || len(rec) <= ii {
			continue
		}
		e := Equity{Symbol: strings.TrimSpace(rec[si]), ISIN: strings.TrimSpace(rec[ii])}
		if e.Symbol == "" {
			continue
		}
		bySymbol[e.Symbol] = e
		k := match.NormalizeCompany(rec[ni])
		if old, dup := byName[k]; dup && old.Symbol != e.Symbol {
			ambiguous[k] = true
		}
		byName[k] = e
	}
	return nil
}

// refreshEquities loads the equity list once a day; on failure it retries after 30 minutes and the feed
// keeps working without symbols.
func (c *Client) refreshEquities(ctx context.Context) error {
	r := &c.rss
	now := time.Now()
	if (!r.loadedAt.IsZero() && now.Sub(r.loadedAt) < 24*time.Hour) || now.Before(r.retryAt) {
		return nil
	}
	body, _, _, err := c.archGet(ctx, equityPath, "")
	if err == nil {
		bodies := [][]byte{body}
		// The SME list is optional: without it SME filings just stay without symbols.
		if sme, _, _, serr := c.archGet(ctx, smePath, ""); serr == nil {
			bodies = append(bodies, sme)
		} else if c.Logf != nil {
			c.Logf("WARN NSE SME equity list: %v (SME filings stay without symbols)", serr)
		}
		var byName, bySym map[string]Equity
		if byName, bySym, err = ParseEquityList(bodies...); err == nil {
			r.byName, r.symbols, r.loadedAt = byName, bySym, now
			return nil
		}
	}
	r.retryAt = now.Add(30 * time.Minute)
	return fmt.Errorf("NSE equity list: %w (feed continues without symbols)", err)
}

// NSERSSLatest returns the day's announcements from NSE's RSS feed. It returns no rows and no error when
// the feed has not changed (HTTP 304). An equity-list failure is not an error here: it goes to c.Logf and
// the rows come back without symbols. Symbol and ISIN come from the equity list: by company name, else by
// the attachment-name prefix when that is a known symbol; otherwise they stay empty.
func (c *Client) NSERSSLatest(ctx context.Context) ([]announce.Announcement, error) {
	r := &c.rss
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := c.refreshEquities(ctx); err != nil && c.Logf != nil {
		c.Logf("WARN %v", err)
	}
	body, hdr, code, err := c.archGet(ctx, rssPath, r.lastMod)
	if err != nil {
		return nil, err
	}
	if code == http.StatusNotModified {
		return nil, nil
	}
	rows, _, err := announce.ParseNSERSS(body)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		a := &rows[i]
		e, ok := r.byName[match.NormalizeCompany(a.Company)]
		if !ok {
			e, ok = r.symbols[announce.SymbolFromAttachment(a.AttachmentURL)]
		}
		if ok {
			a.Symbol, a.ISIN = e.Symbol, e.ISIN
		}
	}
	r.lastMod = hdr.Get("Last-Modified")
	return rows, nil
}
