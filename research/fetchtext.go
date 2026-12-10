// Fetchtext downloads the attachment text of a blind sample of labelled December filings from the exchanges
// (public links), for the "smarter LLM" test. Run from collector/: go run ../research/fetchtext.go COPY.db OUTDIR
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"stonks/announce"
	"stonks/attach"
)

func main() {
	db, err := sql.Open("sqlite", "file:"+os.Args[1]+"?mode=ro")
	if err != nil {
		panic(err)
	}
	rows, err := db.Query(`SELECT s.id, s.direction, s.materiality, s.text_chars, a.source, COALESCE(a.symbol,''), COALESCE(a.scrip_code,''), COALESCE(a.company,''),
 COALESCE(a.category,''), COALESCE(a.headline,''), COALESCE(a.attachment_url,''), COALESCE(a.attachment_name,''), a.disseminated_ms, m.features_json
 FROM signals s JOIN announcements a ON a.id=s.announcement_id JOIN ml_rows m ON m.signal_id=s.id WHERE m.label_status='ok' AND s.text_chars > 300 ORDER BY s.id`)
	if err != nil {
		panic(err)
	}
	type rec struct {
		ID                                  int64
		Dir, Mat, Company, Cat, Head, Filed string
		Pre                                 map[string]any
		Text                                string
		a                                   announce.Announcement
	}
	var must, rest []*rec
	for rows.Next() {
		r := &rec{}
		var ms int64
		var chars int
		var f string
		a := &r.a
		if err := rows.Scan(&r.ID, &r.Dir, &r.Mat, &chars, &a.Source, &a.Symbol, &a.ScripCode, &r.Company, &r.Cat, &r.Head, &a.AttachmentURL, &a.AttachmentName, &ms, &f); err != nil {
			panic(err)
		}
		a.Company, a.DisseminatedAt = r.Company, time.UnixMilli(ms)
		r.Filed = time.UnixMilli(ms).In(announce.IST).Format("Mon 2 Jan 15:04")
		_ = json.Unmarshal([]byte(f), &r.Pre)
		if r.Dir != "neutral" || r.Mat != "low" {
			must = append(must, r)
		} else {
			rest = append(rest, r)
		}
	}
	rng := rand.New(rand.NewSource(42))
	rng.Shuffle(len(rest), func(i, j int) { rest[i], rest[j] = rest[j], rest[i] })
	pick := append(must, rest[:min(len(rest), 240-len(must))]...)
	rng.Shuffle(len(pick), func(i, j int) { pick[i], pick[j] = pick[j], pick[i] })
	fx := attach.New(filepath.Join(os.Args[2], "cache"))
	var out [4]strings.Builder
	key := map[string]int64{}
	ok := 0
	for _, r := range pick {
		ctx, c := context.WithTimeout(context.Background(), 60*time.Second)
		t, err := fx.Text(ctx, r.a)
		c()
		time.Sleep(400 * time.Millisecond)
		if err != nil || len(t) < 200 {
			fmt.Println("skip", r.ID, err, len(t))
			continue
		}
		t = strings.Join(strings.Fields(t), " ")
		if len(t) > 5000 {
			t = t[:4000] + " [...] " + t[len(t)-1000:]
		}
		id := fmt.Sprintf("F%03d", ok+1)
		key[id] = r.ID
		p := r.Pre
		fmt.Fprintf(&out[ok%4], "### %s\nCompany: %s\nCategory: %s\nHeadline: %s\nFiled: %s IST\nStock before the filing, %%: 1d %v, 5d %v, 20d %v, daily volatility %v, today so far %v\nText: %s\n\n",
			id, r.Company, r.Cat, r.Head, r.Filed, p["pre_1d_pct"], p["pre_5d_pct"], p["pre_20d_pct"], p["pre_vol_20d_pct"], p["today_pct"], t)
		ok++
	}
	for i := range out {
		_ = os.WriteFile(filepath.Join(os.Args[2], fmt.Sprintf("blind_%d.txt", i+1)), []byte(out[i].String()), 0o644)
	}
	b, _ := json.Marshal(key)
	_ = os.MkdirAll(filepath.Join(os.Args[2], "key"), 0o755)
	_ = os.WriteFile(filepath.Join(os.Args[2], "key", "key.json"), b, 0o600)
	fmt.Println("must", len(must), "written", ok)
}
