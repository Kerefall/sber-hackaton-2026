package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/config"
)

// Фейковые OAuth и чат GigaChat: настоящие ключи и сеть не нужны.
func TestGigaChat(t *testing.T) {
	var tokens atomic.Int32
	uuidRE := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth":
			if r.Header.Get("Authorization") != "Basic test-key" || !uuidRE.MatchString(r.Header.Get("RqUID")) {
				http.Error(w, "bad auth", 401)
				return
			}
			_ = r.ParseForm()
			if r.Form.Get("scope") != "GIGACHAT_API_PERS" {
				http.Error(w, "bad scope", 400)
				return
			}
			n := tokens.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": fmt.Sprintf("tok%d", n), "expires_at": time.Now().Add(30 * time.Minute).UnixMilli()})
		case "/api/v1/chat/completions":
			if r.Header.Get("Authorization") != "Bearer tok1" {
				http.Error(w, "bad token", 401)
				return
			}
			var req oaReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Model != "GigaChat" {
				http.Error(w, "bad model", 400)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "Привет!"}}},
				"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 2},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p, err := New(config.LLMConfig{Provider: "gigachat", GigaChatAuthKey: "test-key", GigaChatScope: "GIGACHAT_API_PERS",
		GigaChatOAuthURL: srv.URL + "/oauth", GigaChatBaseURL: srv.URL + "/api/v1", GigaChatModel: "GigaChat"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name() != "gigachat" {
		t.Fatal(p.Name())
	}
	for i := 0; i < 3; i++ {
		out, _, err := p.Complete(context.Background(), Request{Messages: []Message{{Role: "user", Content: "привет"}}})
		if err != nil || out != "Привет!" {
			t.Fatalf("%q %v", out, err)
		}
	}
	if tokens.Load() != 1 {
		t.Fatalf("token must be cached, got %d requests", tokens.Load())
	}
	// неверный ключ — понятная ошибка без утечки тела ответа
	bad, _ := New(config.LLMConfig{Provider: "gigachat", GigaChatAuthKey: "wrong", GigaChatScope: "GIGACHAT_API_PERS",
		GigaChatOAuthURL: srv.URL + "/oauth", GigaChatBaseURL: srv.URL + "/api/v1", GigaChatModel: "GigaChat"})
	if _, _, err := bad.Complete(context.Background(), Request{Messages: []Message{{Role: "user", Content: "x"}}}); err == nil || err.Error() != "gigachat oauth: http 401" {
		t.Fatal(err)
	}
	if _, err := New(config.LLMConfig{Provider: "gigachat", GigaChatAuthKey: "k", GigaChatCAFile: "nope.pem"}); err == nil {
		t.Fatal("missing CA file must fail")
	}
}
