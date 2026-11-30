// Command api serves the read-only signals API (F10, D-088):
//
//	go run ./cmd/api -db ~/spike/collector.db            # http://127.0.0.1:8080
//	curl -s 'http://127.0.0.1:8080/v1/signals?limit=5'
//	curl -s 'http://127.0.0.1:8080/v1/signals/42'
//	curl -s 'http://127.0.0.1:8080/v1/scorecard?model=gemini:gemini-3.5-flash-lite'
//
// The database is opened read-only. It listens on localhost only unless -addr says otherwise; there is
// no authentication, so do not expose it to a network without adding some.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"time"

	_ "modernc.org/sqlite"

	"stonks/api"
)

func main() {
	dbPath := flag.String("db", "collector.db", "SQLite file written by the collector")
	addr := flag.String("addr", "127.0.0.1:8080", "listen address (localhost only by default)")
	flag.Parse()

	if _, err := os.Stat(*dbPath); err != nil {
		log.Fatalf("database: %v", err)
	}
	db, err := sql.Open("sqlite", "file:"+*dbPath+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	srv := &http.Server{Addr: *addr, Handler: api.New(db).Handler(), ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shut)
	}()
	log.Printf("signals API on http://%s (read-only %s, schema v%d)", *addr, *dbPath, api.SchemaVersion)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
