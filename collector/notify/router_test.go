package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestRouterFallsBackToMainChat(t *testing.T) {
	r, err := NewRouter("telegram", env(map[string]string{"TELEGRAM_BOT_TOKEN": "1:abc", "TELEGRAM_CHAT_ID": "-100"}), nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Up.ChatID != "-100" || r.Down.ChatID != "-100" || r.Trades != nil {
		t.Fatalf("unset chats must fall back to main and trades must be off: %+v", r)
	}
	if _, _, ok, err := r.Trade(context.Background(), "x", Ref{}); ok || err != nil {
		t.Fatalf("Trade without a trades chat: ok=%v err=%v", ok, err)
	}
}

func TestRouterPerDirectionChats(t *testing.T) {
	r, err := NewRouter("telegram", env(map[string]string{
		"TELEGRAM_BOT_TOKEN": "1:abc", "TELEGRAM_CHAT_ID": "-100",
		"TELEGRAM_UP_CHAT_ID": "-200", "TELEGRAM_UP_BOT_TOKEN": "2:def",
		"TELEGRAM_DOWN_CHAT_ID":   "-300", // main bot
		"TELEGRAM_TRADES_CHAT_ID": "-400",
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	if tg := r.Up.S.(*Telegram); tg.Token != "2:def" || tg.ChatID != "-200" {
		t.Errorf("up route: %+v", tg)
	}
	if tg := r.Down.S.(*Telegram); tg.Token != "1:abc" || tg.ChatID != "-300" {
		t.Errorf("down route must reuse the main token: %+v", tg)
	}
	if r.Trades == nil || r.Trades.ChatID != "-400" {
		t.Fatalf("trades route: %+v", r.Trades)
	}
	for chat, want := range map[string]Sender{"": r.Main.S, "-100": r.Main.S, "-200": r.Up.S, "-300": r.Down.S, "-400": r.Trades.S} {
		if s, found := r.ForChat(chat); !found || s != want {
			t.Errorf("ForChat(%q) wrong (found=%v)", chat, found)
		}
	}
	if s, found := r.ForChat("-999"); found || s != r.Main.S {
		t.Error("unknown chat must fall back to main with found=false")
	}
}

func TestRouterRejectsBadSetup(t *testing.T) {
	cases := map[string]map[string]string{
		"token without chat": {"TELEGRAM_BOT_TOKEN": "1:abc", "TELEGRAM_CHAT_ID": "-100", "TELEGRAM_UP_BOT_TOKEN": "2:def"},
		"username chat":      {"TELEGRAM_BOT_TOKEN": "1:abc", "TELEGRAM_CHAT_ID": "-100", "TELEGRAM_DOWN_CHAT_ID": "my channel"},
		"no main":            {"TELEGRAM_UP_CHAT_ID": "-200"},
	}
	for name, e := range cases {
		if _, err := NewRouter("telegram", env(e), nil); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestRouterPrintModeLabelsChats(t *testing.T) {
	var buf bytes.Buffer
	r, err := NewRouter("print", env(map[string]string{"TELEGRAM_DOWN_CHAT_ID": "-300", "TELEGRAM_TRADES_CHAT_ID": "-400"}), &buf)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, chat, err := r.Alert(ctx, "down", "d"); err != nil || chat != "-300" {
		t.Fatalf("down alert chat=%q err=%v", chat, err)
	}
	if _, chat, err := r.Alert(ctx, "UP", "u"); err != nil || chat != "" {
		t.Fatalf("up alert must go to main: chat=%q err=%v", chat, err)
	}
	r.Trade(ctx, "t", Ref{})
	out := buf.String()
	for _, want := range []string{"would send to down ----\nd\n", "would send to main ----\nu\n", "would send to trades ----\nt\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestGetUpdatesAndUsername(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			w.Write([]byte(`{"ok":true,"result":[{"update_id":7,"message":{"message_id":42,"date":1764800000,"text":"/open","chat":{"id":-5250105412}}},{"update_id":8}]}`))
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			w.Write([]byte(`{"ok":true,"result":{"username":"StonksBot"}}`))
		default:
			w.Write([]byte(`{"ok":false,"description":"bad request: secret 1:abc"}`))
		}
	}))
	defer srv.Close()
	tg := NewTelegram("1:abc", "-100")
	tg.BaseURL = srv.URL
	ups, err := tg.GetUpdates(context.Background(), 0, time.Second)
	if err != nil || len(ups) != 2 || ups[0].ID != 7 || ups[0].ChatID != "-5250105412" || ups[0].MessageID != 42 || ups[0].Text != "/open" || ups[1].Text != "" {
		t.Fatalf("updates: %+v %v", ups, err)
	}
	if name, err := tg.Username(context.Background()); err != nil || name != "StonksBot" {
		t.Fatalf("username %q %v", name, err)
	}
	if err := tg.SetCommands(context.Background(), [][2]string{{"open", "x"}}); err == nil || strings.Contains(err.Error(), "1:abc") {
		t.Fatalf("error must be returned with the token scrubbed: %v", err)
	}
}

// A paper trade replies to its alert in the UP/DOWN chat (cross-chat reply); when Telegram refuses, it is
// sent as a plain message instead.
func TestTradeRepliesToAlertInOtherChat(t *testing.T) {
	var bodies []map[string]any
	refuse := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got map[string]any
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &got)
		bodies = append(bodies, got)
		if refuse && got["reply_parameters"] != nil {
			w.WriteHeader(400)
			w.Write([]byte(`{"ok":false,"description":"Bad Request: message to be replied not found"}`))
			return
		}
		w.Write([]byte(`{"ok":true,"result":{"message_id":9}}`))
	}))
	defer srv.Close()
	tg := NewTelegram("1:x", "-400")
	tg.BaseURL = srv.URL
	var warned string
	r := &Router{Main: Route{Name: "main", ChatID: "-100"}, Trades: &Route{Name: "trades", ChatID: "-400", S: tg},
		Warn: func(f string, a ...any) { warned = fmt.Sprintf(f, a...) }}
	ctx := context.Background()

	id, chat, ok, err := r.Trade(ctx, "t", Ref{ChatID: "-200", MessageID: 41})
	if err != nil || !ok || id != 9 || chat != "-400" {
		t.Fatalf("id=%d chat=%q ok=%v err=%v", id, chat, ok, err)
	}
	rp, _ := bodies[0]["reply_parameters"].(map[string]any)
	if bodies[0]["chat_id"] != "-400" || rp["chat_id"] != float64(-200) || rp["message_id"] != float64(41) {
		t.Errorf("cross-chat reply body wrong: %v", bodies[0])
	}
	if _, has := rp["allow_sending_without_reply"]; has {
		t.Errorf("allow_sending_without_reply must not be sent for another chat: %v", rp)
	}

	// Alert in the main chat (stored chat id ""): the main chat id is used.
	bodies = nil
	r.Trade(ctx, "t", Ref{MessageID: 5})
	if rp, _ := bodies[0]["reply_parameters"].(map[string]any); rp["chat_id"] != float64(-100) {
		t.Errorf("main-chat alert: %v", bodies[0])
	}

	// Refused: falls back to a plain message and warns.
	bodies, refuse = nil, true
	if id, _, _, err := r.Trade(ctx, "t", Ref{ChatID: "-200", MessageID: 41}); err != nil || id != 9 {
		t.Fatalf("fallback id=%d err=%v", id, err)
	}
	if len(bodies) != 2 || bodies[1]["reply_parameters"] != nil || !strings.Contains(warned, "not threaded") {
		t.Errorf("fallback: bodies=%v warned=%q", bodies, warned)
	}

	// Alert only printed (message id 0): plain message, no reply attempt.
	bodies = nil
	r.Trade(ctx, "t", Ref{ChatID: "-200"})
	if len(bodies) != 1 || bodies[0]["reply_parameters"] != nil {
		t.Errorf("no alert message: %v", bodies)
	}
}
