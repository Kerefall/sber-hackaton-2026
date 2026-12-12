package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const token = "123456:SECRET-token"

func fake(t *testing.T, h func(method string, body map[string]any) (int, string)) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := "/bot" + token + "/"
		if !strings.HasPrefix(r.URL.Path, prefix) {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":404,"description":"Not Found"}`))
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		code, resp := h(strings.TrimPrefix(r.URL.Path, prefix), body)
		w.WriteHeader(code)
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, token)
}

func TestClientCalls(t *testing.T) {
	var sent map[string]any
	c := fake(t, func(method string, body map[string]any) (int, string) {
		switch method {
		case "getMe":
			return 200, `{"ok":true,"result":{"id":1,"is_bot":true,"username":"pulse_bot"}}`
		case "getUpdates":
			return 200, `{"ok":true,"result":[{"update_id":7,"message":{"message_id":1,"chat":{"id":42,"type":"private"},"from":{"id":42,"username":"ivan"},"text":"/start abc"}}]}`
		case "sendMessage":
			sent = body
			if body["chat_id"].(float64) == 13 {
				return 403, `{"ok":false,"error_code":403,"description":"Forbidden: bot was blocked by the user"}`
			}
			if body["chat_id"].(float64) == 14 {
				return 429, `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":17}}`
			}
			return 200, `{"ok":true,"result":{"message_id":5}}`
		}
		return 400, `{"ok":false,"error_code":400,"description":"unknown"}`
	})
	ctx := context.Background()
	me, err := c.GetMe(ctx)
	if err != nil || me.Username != "pulse_bot" {
		t.Fatalf("getMe: %+v %v", me, err)
	}
	ups, err := c.GetUpdates(ctx, 0, 1)
	if err != nil || len(ups) != 1 || ups[0].Message.Chat.ID != 42 || ups[0].Message.Text != "/start abc" {
		t.Fatalf("getUpdates: %+v %v", ups, err)
	}
	if err := c.SendMessage(ctx, 42, "<b>Привет</b>"); err != nil || sent["parse_mode"] != "HTML" {
		t.Fatalf("sendMessage: %v %v", sent, err)
	}
	err = c.SendMessage(ctx, 13, "x")
	if !Blocked(err) {
		t.Fatalf("403 — бот заблокирован: %v", err)
	}
	err = c.SendMessage(ctx, 14, "x")
	var ae *APIError
	if !errors.As(err, &ae) || ae.RetryAfter != 17 || Blocked(err) {
		t.Fatalf("429: %v", err)
	}
}

func TestTokenNeverLeaks(t *testing.T) {
	c := New("http://127.0.0.1:1", token) // порт закрыт — сетевая ошибка
	err := c.SendMessage(context.Background(), 1, "x")
	if err == nil || strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), token) {
		t.Fatalf("ошибка не должна содержать токен: %v", err)
	}
}

func TestEscape(t *testing.T) {
	if got := Escape(`<script> & "x"`); got != `&lt;script&gt; &amp; "x"` {
		t.Fatal(got)
	}
}
