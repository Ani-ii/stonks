package notify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Sender is one chat: Telegram or Printer.
type Sender interface {
	Send(ctx context.Context, text string) (int64, error)
	Reply(ctx context.Context, text string, replyTo int64) (int64, error)
}

// CrossReplier can reply to a message of another chat (Telegram and Printer do).
type CrossReplier interface {
	ReplyIn(ctx context.Context, text, chatID string, msgID int64) (int64, error)
}

// Ref points at a sent message: the alert a paper trade belongs to. ChatID "" is the main chat; MessageID 0
// means the alert was only printed, so there is nothing to reply to.
type Ref struct {
	ChatID    string
	MessageID int64
}

// PhotoSender can post images (Telegram and Printer do).
type PhotoSender interface {
	Photo(ctx context.Context, png []byte, caption string, replyTo int64) (int64, error)
}

// Route is a named chat. ChatID is what gets stored with each alert so its verdict goes to the same chat.
type Route struct {
	Name   string // main, up, down, trades
	ChatID string
	S      Sender
}

// Router splits messages across chats (D-098). Every chat but the main one is optional:
//
//	TELEGRAM_BOT_TOKEN, TELEGRAM_CHAT_ID                 main chat: digest, NEUTRAL, anything unrouted
//	TELEGRAM_UP_CHAT_ID, TELEGRAM_UP_BOT_TOKEN           UP alerts and their verdicts
//	TELEGRAM_DOWN_CHAT_ID, TELEGRAM_DOWN_BOT_TOKEN       DOWN alerts and their verdicts
//	TELEGRAM_TRADES_CHAT_ID, TELEGRAM_TRADES_BOT_TOKEN   paper-trade entry and result messages
//
// An unset chat id means: UP/DOWN go to the main chat, paper-trade messages are not sent. An unset token
// means the main bot is used (it must then be a member of that chat).
type Router struct {
	Main, Up, Down Route
	Trades         *Route // nil = no paper-trade messages
	// Warn, if set, gets a line when a paper trade could not be threaded under its alert and was sent as a
	// plain message instead.
	Warn func(format string, args ...any)
}

// NewRouter builds the routes for mode "telegram" or "print" from environment values. Print mode labels each
// message with its route, so routing can be checked without sending anything.
func NewRouter(mode string, getenv func(string) string, w io.Writer) (*Router, error) {
	mainTok, mainChat := getenv("TELEGRAM_BOT_TOKEN"), getenv("TELEGRAM_CHAT_ID")
	build := func(name, tok, chat string) (Route, error) {
		if mode == "print" {
			return Route{Name: name, ChatID: chat, S: Printer{W: w, Label: name}}, nil
		}
		tg := NewTelegram(tok, chat)
		if err := tg.Check(); err != nil {
			return Route{}, fmt.Errorf("%s chat: %w", name, err)
		}
		return Route{Name: name, ChatID: chat, S: tg}, nil
	}
	if mode != "print" && mode != "telegram" {
		return nil, fmt.Errorf("unknown notify mode %q", mode)
	}
	r := &Router{}
	var err error
	if r.Main, err = build("main", mainTok, mainChat); err != nil {
		return nil, err
	}
	r.Up, r.Down = r.Main, r.Main
	for _, name := range []string{"up", "down", "trades"} {
		pre := "TELEGRAM_" + strings.ToUpper(name) + "_"
		tok, chat := getenv(pre+"BOT_TOKEN"), getenv(pre+"CHAT_ID")
		if chat == "" {
			if tok != "" {
				return nil, errors.New(pre + "BOT_TOKEN is set but " + pre + "CHAT_ID is not")
			}
			continue
		}
		if tok == "" {
			tok = mainTok
		}
		rt, err := build(name, tok, chat)
		if err != nil {
			return nil, err
		}
		switch name {
		case "up":
			r.Up = rt
		case "down":
			r.Down = rt
		case "trades":
			r.Trades = &rt
		}
	}
	return r, nil
}

// Alert sends an alert to the chat for its direction and returns the message id and the chat id used.
func (r *Router) Alert(ctx context.Context, direction, text string) (int64, string, error) {
	rt := r.Main
	switch strings.ToLower(direction) {
	case "up":
		rt = r.Up
	case "down":
		rt = r.Down
	}
	id, err := rt.S.Send(ctx, text)
	return id, rt.ChatID, err
}

// Trade sends a paper-trade message to the trades chat as a reply to its alert in the UP/DOWN chat, so the
// news is one tap away (cross-chat reply). If Telegram refuses that (bot not in the alert's chat, alert
// deleted, ...), the message is sent without the reply. ok is false when no trades chat is configured
// (nothing is sent).
func (r *Router) Trade(ctx context.Context, text string, alert Ref) (id int64, chatID string, ok bool, err error) {
	if r.Trades == nil {
		return 0, "", false, nil
	}
	if alert.MessageID > 0 {
		src := alert.ChatID
		if src == "" {
			src = r.Main.ChatID
		}
		if cr, can := r.Trades.S.(CrossReplier); can && src != "" {
			id, err = cr.ReplyIn(ctx, text, src, alert.MessageID)
			var rl *RateLimitError
			if err == nil || errors.As(err, &rl) || ctx.Err() != nil {
				return id, r.Trades.ChatID, true, err
			}
			if r.Warn != nil {
				r.Warn("paper trade not threaded under alert %d in chat %s (%v); sending it plain", alert.MessageID, src, err)
			}
		}
	}
	id, err = r.Trades.S.Send(ctx, text)
	return id, r.Trades.ChatID, true, err
}

// ForChat returns the sender for a stored chat id. An empty one (alerts sent before D-098) is the main chat. found is
// false when the chat is no longer configured: the caller should then send to the main chat without
// replying, because a message id from another chat would thread under an unrelated message.
func (r *Router) ForChat(chatID string) (s Sender, found bool) {
	if chatID == "" {
		return r.Main.S, true
	}
	routes := []Route{r.Up, r.Down, r.Main}
	if r.Trades != nil {
		routes = append(routes, *r.Trades)
	}
	for _, rt := range routes {
		if rt.ChatID == chatID {
			return rt.S, true
		}
	}
	return r.Main.S, false
}

// Photo posts a PNG in the chat with the given id, as a reply to replyTo (the chart under its alert, D-101).
func (r *Router) Photo(ctx context.Context, chatID string, png []byte, caption string, replyTo int64) error {
	s, found := r.ForChat(chatID)
	if !found {
		replyTo = 0
	}
	ps, ok := s.(PhotoSender)
	if !ok {
		return errors.New("chat cannot send photos")
	}
	_, err := ps.Photo(ctx, png, caption, replyTo)
	return err
}
