// Command bot listens for chat commands (/open, /stats, /help) and answers them (D-099). It answers only in
// the chats configured for the router (main, UP, DOWN, trades): anyone can add a bot to a group, so other
// chats are ignored. Read-only on the database. Needs TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID (and the
// optional TELEGRAM_{UP,DOWN,TRADES}_CHAT_ID) from ~/.stonks.env; with UPSTOX_ANALYTICS_TOKEN (read-only)
// /open also shows entry, target and stop-loss in rupees. Only one getUpdates reader may run per
// bot token: run this on the VM only.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "modernc.org/sqlite"

	"stonks/bot"
	"stonks/livetrade"
	"stonks/notify"
	"stonks/store"
	"stonks/upstox"
)

func main() {
	dbPath := flag.String("db", "collector.db", "SQLite database (opened read-only)")
	model := flag.String("model", "", "only count signals from this model (default: all)")
	wait := flag.Duration("poll", 50*time.Second, "long-poll wait per getUpdates call")
	flag.Parse()

	rt, err := notify.NewRouter("telegram", os.Getenv, nil)
	if err != nil {
		log.Fatalf("telegram: %v", err)
	}
	allowed := map[string]bool{rt.Main.ChatID: true, rt.Up.ChatID: true, rt.Down.ChatID: true}
	if rt.Trades != nil {
		allowed[rt.Trades.ChatID] = true
	}
	tg := notify.NewTelegram(os.Getenv("TELEGRAM_BOT_TOKEN"), os.Getenv("TELEGRAM_CHAT_ID"))

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	db, err := sql.Open("sqlite", "file:"+*dbPath+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	name, err := tg.Username(ctx)
	if err != nil {
		log.Fatalf("getMe: %v", err)
	}
	if err := tg.SetCommands(ctx, bot.Commands); err != nil {
		log.Printf("WARN setting the command menu: %v", err)
	}
	b := &bot.Bot{Src: store.NewEval(db), Model: *model, Username: name}
	// Rupee prices in /open need the read-only Upstox token (D-101); without it /open lists trades only.
	if tok := os.Getenv("UPSTOX_ANALYTICS_TOKEN"); tok != "" {
		up, isins := upstox.New(tok), store.New(db)
		b.Entry = func(ctx context.Context, t store.OpenTrade) (float64, bool, error) {
			isin, err := isins.ISINFor(ctx, t.ISIN, t.Symbol, t.Scrip)
			if err != nil || isin == "" {
				return 0, false, err
			}
			from := time.UnixMilli(t.FiledMs)
			if d, err := time.ParseInLocation("2006-01-02", t.EntryDay, livetrade.IST); err == nil {
				from = d // stored entry day (late alert, holiday): midnight of it enters that day (D-104)
			}
			return livetrade.NextOpen(ctx, up, isin, from, time.Now())
		}
	}
	started := time.Now()
	log.Printf("bot started: @%s, %d chats allowed, model=%q", name, len(allowed), *model)

	var offset int64
	for ctx.Err() == nil {
		ups, err := tg.GetUpdates(ctx, offset, *wait)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			pause := 10 * time.Second
			var rl *notify.RateLimitError
			if errors.As(err, &rl) && rl.RetryAfter > 0 {
				pause = rl.RetryAfter
			}
			log.Printf("WARN getUpdates: %v; retrying in %v", err, pause)
			sleep(ctx, pause)
			continue
		}
		for _, u := range ups {
			offset = u.ID + 1
			cmd := b.Parse(u.Text)
			if cmd == "" {
				continue
			}
			if !allowed[u.ChatID] {
				log.Printf("ignored /%s from chat %s (not configured)", cmd, u.ChatID)
				continue
			}
			if u.Date.Before(started.Add(-2 * time.Minute)) {
				log.Printf("skipped /%s sent before this start", cmd)
				continue
			}
			text, ok, err := b.Answer(ctx, cmd)
			if err != nil {
				log.Printf("ERROR /%s: %v", cmd, err)
				text, ok = "Sorry, that failed; see bot.log on the server.", true
			}
			if !ok {
				continue
			}
			dst, _ := rt.ForChat(u.ChatID)
			if _, err := dst.Reply(ctx, text, u.MessageID); err != nil {
				log.Printf("ERROR replying to /%s: %v", cmd, err)
				continue
			}
			log.Printf("answered /%s in chat %s", cmd, u.ChatID)
		}
	}
	log.Print("bot stopped")
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
