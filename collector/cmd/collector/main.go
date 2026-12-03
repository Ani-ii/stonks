// Command collector polls NSE and BSE announcements and stores them in SQLite.
//
//	go run ./cmd/collector -db collector.db -interval 5s
package main

import (
	"context"
	"database/sql"
	"flag"
	"log"
	"os"
	"os/signal"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver (no C compiler needed on Windows)

	"stonks/fetch"
	"stonks/poller"
	"stonks/store"
)

func main() {
	dbPath := flag.String("db", "collector.db", "SQLite file")
	interval := flag.Duration("interval", 5*time.Second, "delay between polling cycles")
	bsePages := flag.Int("bse-pages", 3, "max BSE pages per cycle")
	bseDays := flag.Int("bse-days", 0, "BSE date range start: days back from today (0 = today only)")
	nseFeed := flag.String("nse", "rss", "NSE source: rss (public RSS feed, D-096), api (JSON API, blocked since 3 Dec 2026) or off")
	nseInterval := flag.Duration("nse-interval", time.Minute, "delay between NSE RSS polls (the feed is a ~400 KB file; unchanged polls get a 304)")
	flag.Parse()

	logger := log.New(os.Stdout, "", log.LstdFlags|log.Lmicroseconds)
	db, err := sql.Open("sqlite", "file:"+*dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		logger.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1) // single writer

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	st := store.New(db)
	if err := st.Migrate(ctx); err != nil {
		logger.Fatalf("migrate: %v", err)
	}
	fc := fetch.New()
	fc.Logf = logger.Printf
	p := poller.New(fc, st, *interval, logger)
	p.MaxBSEPages = *bsePages
	p.BSEDays = *bseDays
	switch *nseFeed {
	case "rss":
		fc.NSEFeed = "rss"
		p.NSECap = 0 // the RSS feed lists the whole day, so the 20-row gap warning does not apply
		p.NSEInterval = *nseInterval
	case "api":
		fc.NSEFeed = "api"
	case "off":
		p.NoNSE = true
	default:
		logger.Fatalf("unknown -nse %q (rss, api or off)", *nseFeed)
	}
	logger.Printf("collector started: db=%s interval=%v nse=%s (Ctrl+C to stop)", *dbPath, *interval, *nseFeed)
	p.Run(ctx)
}
