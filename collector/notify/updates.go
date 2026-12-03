package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Update is an incoming chat message (only the fields the bot listener needs, D-099).
type Update struct {
	ID        int64
	ChatID    string
	MessageID int64
	Text      string
	Date      time.Time
}

// call posts a Bot API method and decodes "result" into out. The token is scrubbed from errors.
func (t *Telegram) call(ctx context.Context, client *http.Client, method string, params map[string]any, out any) error {
	body, _ := json.Marshal(params)
	req, err := http.NewRequestWithContext(ctx, "POST", fmt.Sprintf("%s/bot%s/%s", strings.TrimRight(t.BaseURL, "/"), t.Token, method), bytes.NewReader(body))
	if err != nil {
		return errors.New(t.redact(err.Error()))
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return errors.New(t.redact(err.Error()))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var r struct {
		OK          bool            `json:"ok"`
		Description string          `json:"description"`
		Result      json.RawMessage `json:"result"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	_ = json.Unmarshal(raw, &r)
	if resp.StatusCode == http.StatusTooManyRequests {
		return &RateLimitError{RetryAfter: time.Duration(r.Parameters.RetryAfter) * time.Second}
	}
	if !r.OK {
		return fmt.Errorf("telegram %s http %d: %s", method, resp.StatusCode, t.redact(r.Description))
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

// GetUpdates long-polls for new messages from offset (the last update id + 1), waiting up to wait.
func (t *Telegram) GetUpdates(ctx context.Context, offset int64, wait time.Duration) ([]Update, error) {
	client := &http.Client{Timeout: wait + 20*time.Second}
	var res []struct {
		UpdateID int64 `json:"update_id"`
		Message  *struct {
			MessageID int64  `json:"message_id"`
			Date      int64  `json:"date"`
			Text      string `json:"text"`
			Chat      struct {
				ID int64 `json:"id"`
			} `json:"chat"`
		} `json:"message"`
	}
	err := t.call(ctx, client, "getUpdates", map[string]any{
		"offset": offset, "timeout": int(wait.Seconds()), "allowed_updates": []string{"message"},
	}, &res)
	if err != nil {
		return nil, err
	}
	out := make([]Update, 0, len(res))
	for _, u := range res {
		up := Update{ID: u.UpdateID}
		if m := u.Message; m != nil {
			up.ChatID, up.MessageID, up.Text, up.Date = strconv.FormatInt(m.Chat.ID, 10), m.MessageID, m.Text, time.Unix(m.Date, 0)
		}
		out = append(out, up)
	}
	return out, nil
}

// Username returns the bot's @username without the @ (getMe), used to tell "/open@thisbot" from commands
// addressed to another bot in the same group.
func (t *Telegram) Username(ctx context.Context) (string, error) {
	var me struct {
		Username string `json:"username"`
	}
	err := t.call(ctx, t.HTTP, "getMe", map[string]any{}, &me)
	return me.Username, err
}

// SetCommands sets the "/" menu Telegram shows for this bot.
func (t *Telegram) SetCommands(ctx context.Context, cmds [][2]string) error {
	list := make([]map[string]string, 0, len(cmds))
	for _, c := range cmds {
		list = append(list, map[string]string{"command": c[0], "description": c[1]})
	}
	return t.call(ctx, t.HTTP, "setMyCommands", map[string]any{"commands": list}, nil)
}
