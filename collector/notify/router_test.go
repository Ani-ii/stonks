package notify

import (
	"bytes"
	"context"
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
	if _, _, ok, err := r.Trade(context.Background(), "x"); ok || err != nil {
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
	r.Trade(ctx, "t")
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
