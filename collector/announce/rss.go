package announce

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"strings"
)

// NSE's public RSS feed of corporate announcements (D-096):
// https://nsearchives.nseindia.com/content/RSS/Online_announcements.xml. It lists the whole current day
// (about 1,000 items on 3 Dec 2026, newest first) and carries no symbol, ISIN or sequence id, so:
//   - SourceID is "rss:" + a hash of link, title, date and description (several items share a link,
//     e.g. all "Spurt in Volume" items have an empty link);
//   - Symbol and ISIN are filled later from NSE's equity list (fetch.Equities).
// Item fields: title = company, link = attachment, description = "<sentence> |SUBJECT: <category>",
// pubDate = "03-Dec-2026 23:18:44" (IST, like the JSON API's exchdisstime).

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	Description string `xml:"description"`
	PubDate     string `xml:"pubDate"`
}

type rssDoc struct {
	Items []rssItem `xml:"channel>item"`
}

// RSSID is the stable SourceID of one feed item.
func RSSID(link, title, pubDate, desc string) string {
	h := sha256.Sum256([]byte(link + "\x00" + title + "\x00" + pubDate + "\x00" + desc))
	return "rss:" + hex.EncodeToString(h[:12])
}

// ParseNSERSS parses the NSE announcements RSS feed. Items with an unparseable date are skipped (counted
// in the second return value) rather than failing the whole feed. Exact duplicate items collapse to one.
func ParseNSERSS(body []byte) ([]Announcement, int, error) {
	var doc rssDoc
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, 0, fmt.Errorf("nse rss: %w", err)
	}
	var out []Announcement
	seen := map[string]bool{}
	bad := 0
	for _, it := range doc.Items {
		title := strings.Join(strings.Fields(it.Title), " ")
		link := strings.TrimSpace(it.Link)
		desc := strings.Join(strings.Fields(it.Description), " ")
		date := strings.TrimSpace(it.PubDate)
		pub, err := parseNSETime(date)
		if err != nil || title == "" {
			bad++
			continue
		}
		id := RSSID(link, title, date, desc)
		if seen[id] {
			continue
		}
		seen[id] = true
		headline, category := desc, ""
		if i := strings.Index(desc, "|SUBJECT:"); i >= 0 {
			headline = strings.TrimSpace(desc[:i])
			category = strings.TrimSpace(desc[i+len("|SUBJECT:"):])
		}
		raw, _ := json.Marshal(map[string]string{"via": "rss", "title": title, "link": link, "description": desc, "pubDate": date})
		out = append(out, Announcement{
			Source: "NSE", SourceID: id, Company: title, Category: category, Headline: headline,
			AttachmentURL: link, SubmittedAt: pub, DisseminatedAt: pub, Raw: raw,
		})
	}
	return out, bad, nil
}

// SymbolFromAttachment returns the leading code of an NSE attachment file name such as
// "LEMONTREE_03122026231818_x.pdf" -> "LEMONTREE". It is NOT always the symbol (414 of 698 old rows
// matched), so callers accept it only when it is a known NSE symbol.
func SymbolFromAttachment(link string) string {
	f := link[strings.LastIndex(link, "/")+1:]
	i := strings.Index(f, "_")
	if i <= 0 || len(f) < i+15 {
		return ""
	}
	for _, r := range f[i+1 : i+15] {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return f[:i]
}
