// Package notify sends messages. Telegram is the real one; Printer writes to a stream so the whole
// pipeline can be tried before a bot token exists.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Telegram struct {
	Token   string
	ChatID  string
	BaseURL string // default https://api.telegram.org
	HTTP    *http.Client
}

func NewTelegram(token, chatID string) *Telegram {
	return &Telegram{Token: token, ChatID: chatID, BaseURL: "https://api.telegram.org", HTTP: &http.Client{Timeout: 20 * time.Second}}
}

var chatIDPattern = regexp.MustCompile(`^(-?\d+|@\w+)$`)

// Check catches the two most common setup mistakes before any message is sent.
func (t *Telegram) Check() error {
	if !strings.Contains(t.Token, ":") {
		return errors.New("TELEGRAM_BOT_TOKEN does not look like a bot token (expected digits, a colon, then letters and digits)")
	}
	if !chatIDPattern.MatchString(t.ChatID) {
		return errors.New("TELEGRAM_CHAT_ID must be the numeric chat id, not a username: send /start to your bot, open https://api.telegram.org/bot<TOKEN>/getUpdates and copy chat.id")
	}
	return nil
}

// RateLimitError means Telegram answered 429.
type RateLimitError struct{ RetryAfter time.Duration }

func (e *RateLimitError) Error() string { return fmt.Sprintf("telegram rate limited (retry after %v)", e.RetryAfter) }

func (t *Telegram) redact(s string) string { return strings.ReplaceAll(s, t.Token, "***") }

// Send posts a plain-text message and returns its message id. The bot token is part of the URL, so any
// error text is scrubbed of it before it can reach a log.
func (t *Telegram) Send(ctx context.Context, text string) (int64, error) { return t.post(ctx, text, "", 0) }

// Reply posts a message as a reply to an earlier one (the verdict under its alert, D-089). replyTo 0 sends
// a plain message; if the original was deleted, Telegram still delivers it (allow_sending_without_reply).
func (t *Telegram) Reply(ctx context.Context, text string, replyTo int64) (int64, error) {
	return t.post(ctx, text, "", replyTo)
}

// ReplyIn posts a message in this chat as a reply to message msgID of another chat (Bot API 7.0 cross-chat
// reply): the paper trade under its UP/DOWN alert. The bot must be able to see that chat. Unlike Reply,
// Telegram refuses (error) when the original cannot be found, so the caller can fall back to Send.
func (t *Telegram) ReplyIn(ctx context.Context, text, chatID string, msgID int64) (int64, error) {
	return t.post(ctx, text, chatID, msgID)
}

func (t *Telegram) post(ctx context.Context, text, replyChat string, replyTo int64) (int64, error) {
	if r := []rune(text); len(r) > 4000 {
		text = string(r[:4000]) + "..."
	}
	msg := map[string]any{"chat_id": t.ChatID, "text": text, "disable_web_page_preview": true}
	switch {
	case replyTo > 0 && replyChat != "" && replyChat != t.ChatID:
		// allow_sending_without_reply is always false for replies in another chat.
		rp := map[string]any{"message_id": replyTo, "chat_id": replyChat}
		if n, err := strconv.ParseInt(replyChat, 10, 64); err == nil {
			rp["chat_id"] = n
		}
		msg["reply_parameters"] = rp
	case replyTo > 0:
		msg["reply_parameters"] = map[string]any{"message_id": replyTo, "allow_sending_without_reply": true}
	}
	body, _ := json.Marshal(msg)
	req, err := http.NewRequestWithContext(ctx, "POST", fmt.Sprintf("%s/bot%s/sendMessage", strings.TrimRight(t.BaseURL, "/"), t.Token), bytes.NewReader(body))
	if err != nil {
		return 0, errors.New(t.redact(err.Error()))
	}
	req.Header.Set("Content-Type", "application/json")
	return t.do(req)
}

func (t *Telegram) do(req *http.Request) (int64, error) {
	resp, err := t.HTTP.Do(req)
	if err != nil {
		return 0, errors.New(t.redact(err.Error()))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var r struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
		Result      struct {
			MessageID int64 `json:"message_id"`
		} `json:"result"`
		Parameters struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	_ = json.Unmarshal(raw, &r)
	if resp.StatusCode == http.StatusTooManyRequests {
		return 0, &RateLimitError{RetryAfter: time.Duration(r.Parameters.RetryAfter) * time.Second}
	}
	if !r.OK {
		return 0, fmt.Errorf("telegram http %d: %s", resp.StatusCode, t.redact(r.Description))
	}
	return r.Result.MessageID, nil
}

// Photo posts a PNG with an optional caption (max 1024 characters), as a reply when replyTo > 0 (D-101).
func (t *Telegram) Photo(ctx context.Context, png []byte, caption string, replyTo int64) (int64, error) {
	if r := []rune(caption); len(r) > 1000 {
		caption = string(r[:1000]) + "..."
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	_ = w.WriteField("chat_id", t.ChatID)
	if caption != "" {
		_ = w.WriteField("caption", caption)
	}
	if replyTo > 0 {
		rp, _ := json.Marshal(map[string]any{"message_id": replyTo, "allow_sending_without_reply": true})
		_ = w.WriteField("reply_parameters", string(rp))
	}
	fw, err := w.CreateFormFile("photo", "chart.png")
	if err != nil {
		return 0, err
	}
	if _, err := fw.Write(png); err != nil {
		return 0, err
	}
	if err := w.Close(); err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", fmt.Sprintf("%s/bot%s/sendPhoto", strings.TrimRight(t.BaseURL, "/"), t.Token), &body)
	if err != nil {
		return 0, errors.New(t.redact(err.Error()))
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	return t.do(req)
}

// Printer writes messages to a stream instead of sending them. Label names the chat (D-098 routes).
type Printer struct {
	W     io.Writer
	Label string
}

func (p Printer) to() string {
	if p.Label == "" {
		return ""
	}
	return " to " + p.Label
}

func (p Printer) Send(_ context.Context, text string) (int64, error) {
	_, err := fmt.Fprintf(p.W, "---- would send%s ----\n%s\n--------------------\n", p.to(), text)
	return 0, err
}

func (p Printer) Reply(_ context.Context, text string, replyTo int64) (int64, error) {
	_, err := fmt.Fprintf(p.W, "---- would send%s (reply to message %d) ----\n%s\n--------------------\n", p.to(), replyTo, text)
	return 0, err
}

func (p Printer) ReplyIn(_ context.Context, text, chatID string, msgID int64) (int64, error) {
	_, err := fmt.Fprintf(p.W, "---- would send%s (reply to message %d in chat %s) ----\n%s\n--------------------\n", p.to(), msgID, chatID, text)
	return 0, err
}

func (p Printer) Photo(_ context.Context, png []byte, caption string, replyTo int64) (int64, error) {
	_, err := fmt.Fprintf(p.W, "---- would send%s a photo (%d bytes PNG, reply to message %d) ----\n%s\n--------------------\n", p.to(), len(png), replyTo, caption)
	return 0, err
}
