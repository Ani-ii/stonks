// Package bot answers chat commands in the configured Telegram chats (D-099): /open lists paper trades
// waiting for their result, /stats shows the paper-trade record. Read-only: it never changes the database.
package bot

import (
	"context"
	"strings"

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
		return report.FormatOpenTrades(open), true, nil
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
