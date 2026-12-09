// Package bot answers chat commands in the configured Telegram chats (D-099): /open lists paper trades
// waiting for their result, /stats shows the paper-trade record. Read-only: it never changes the database.
package bot

import (
	"context"
	"strings"
	"time"

	"stonks/evaluator"
	"stonks/report"
	"stonks/store"
)

// Commands is the "/" menu shown in Telegram.
var Commands = [][2]string{
	{"open", "Paper trades waiting for their result"},
	{"stats", "Paper-trade record"},
	{"help", "What this bot can do"},
}

// Source is the read-only data the commands need (store.Eval).
type Source interface {
	OpenTrades(ctx context.Context, model string) ([]store.OpenTrade, error)
	ClosedTrades(ctx context.Context, model string) ([]store.ClosedTrade, error)
	ScoredRows(ctx context.Context, model string) ([]evaluator.ScoredRow, error)
}

type Bot struct {
	Src      Source
	Model    string
	Username string // the bot's own username, without @
	// Entry finds the entry price of a next-open trade (exact false = estimate from the latest price);
	// nil = /open shows no prices. Live trades carry theirs already.
	Entry func(ctx context.Context, t store.OpenTrade) (price float64, exact bool, err error)
}

// Parse returns the command name of a message ("/open@thisbot 5" -> "open"), or "" when the message is not a
// command or is addressed to another bot.
func (b *Bot) Parse(text string) string {
	f := strings.Fields(text)
	if len(f) == 0 || !strings.HasPrefix(f[0], "/") {
		return ""
	}
	cmd, at, found := strings.Cut(f[0][1:], "@")
	if found && !strings.EqualFold(at, b.Username) {
		return ""
	}
	return strings.ToLower(cmd)
}

// Answer builds the reply to a command; ok is false when there is nothing to answer.
func (b *Bot) Answer(ctx context.Context, cmd string) (text string, ok bool, err error) {
	switch cmd {
	case "":
		return "", false, nil
	case "open":
		open, err := b.Src.OpenTrades(ctx, b.Model)
		if err != nil {
			return "", false, err
		}
		b.fillEntries(ctx, open)
		return report.FormatOpenTrades(open, evaluator.DefaultConfig()), true, nil
	case "stats":
		closed, err := b.Src.ClosedTrades(ctx, b.Model)
		if err != nil {
			return "", false, err
		}
		open, err := b.Src.OpenTrades(ctx, b.Model)
		if err != nil {
			return "", false, err
		}
		rows, err := b.Src.ScoredRows(ctx, b.Model)
		if err != nil {
			return "", false, err
		}
		return report.FormatTradeStats(closed, len(open), evaluator.BuildCard(rows)), true, nil
	default: // /help, /start and anything unknown
		var s strings.Builder
		s.WriteString("Commands:\n")
		for _, c := range Commands {
			s.WriteString("/" + c[0] + " · " + c[1] + "\n")
		}
		s.WriteString("Paper trades only: no real orders are placed.")
		return s.String(), true, nil
	}
}

// fillEntries looks up the entry price of the trades that lack one. A failed lookup just leaves the price
// out; the whole lookup is capped so /open still answers when the price service is slow.
func (b *Bot) fillEntries(ctx context.Context, open []store.OpenTrade) {
	if b.Entry == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for i := range open {
		if open[i].Entry > 0 || i >= 30 || ctx.Err() != nil { // FormatOpenTrades lists 30
			continue
		}
		if p, exact, err := b.Entry(ctx, open[i]); err == nil && p > 0 {
			open[i].Entry, open[i].EntryExact = p, exact
		}
	}
}
