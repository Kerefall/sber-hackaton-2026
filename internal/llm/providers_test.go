package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/pulse/career-assistant/internal/config"
	"github.com/pulse/career-assistant/internal/domain"
)

// Провайдеры проверяются на локальном httptest-сервере: в сеть запросы не уходят.

type captured struct {
	mu     sync.Mutex
	path   string
	header http.Header
	body   map[string]any
}

func (c *captured) save(r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.path, c.header = r.URL.Path, r.Header.Clone()
	b, _ := io.ReadAll(r.Body)
	c.body = map[string]any{}
	_ = json.Unmarshal(b, &c.body)
}

func fakeServer(t *testing.T, got *captured, h func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.save(r)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

var testReq = Request{
	SystemStatic: "Ты карьерный ассистент.", SystemDynamic: "Студент: 2 курс.",
	Messages: []Message{{Role: "user", Content: "Привет"}, {Role: "assistant", Content: "Здравствуй"}, {Role: "user", Content: "   "}, {Role: "user", Content: "Куда расти?"}},
	Purpose:  "chat",
}

// --- OpenAI-совместимый API ---

func newOA(url string) *OpenAICompatible {
	return NewOpenAICompatible(config.LLMConfig{OpenAIBaseURL: url + "/v1/", OpenAIAPIKey: "sk-test", OpenAIModel: "local-model"})
}

func TestOpenAIComplete(t *testing.T) {
	got := &captured{}
	srv := fakeServer(t, got, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"local-model","choices":[{"message":{"role":"assistant","content":"Посмотри аналитику."},"finish_reason":"stop"}],"usage":{"prompt_tokens":120,"completion_tokens":7}}`)
	})
	out, u, err := newOA(srv.URL).Complete(context.Background(), testReq)
	if err != nil || out != "Посмотри аналитику." {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if u.Model != "local-model" || u.InputTokens != 120 || u.OutputTokens != 7 {
		t.Fatalf("usage %+v", u)
	}
	if got.path != "/v1/chat/completions" || got.header.Get("Authorization") != "Bearer sk-test" {
		t.Fatalf("path %s, auth %q", got.path, got.header.Get("Authorization"))
	}
	msgs := got.body["messages"].([]any)
	first := msgs[0].(map[string]any)
	if first["role"] != "system" || first["content"] != "Ты карьерный ассистент.\n\nСтудент: 2 курс." {
		t.Fatalf("system %v", first)
	}
	if got.body["max_tokens"].(float64) != 4000 || got.body["stream"] != false {
		t.Fatalf("body %v", got.body)
	}
}

func TestOpenAIErrors(t *testing.T) {
	got := &captured{}
	mode := "filter"
	srv := fakeServer(t, got, func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "filter":
			fmt.Fprint(w, `{"choices":[{"message":{"content":""},"finish_reason":"content_filter"}]}`)
		case "empty":
			fmt.Fprint(w, `{"choices":[]}`)
		case "http":
			w.WriteHeader(503)
			fmt.Fprint(w, strings.Repeat("перегружено ", 1000))
		}
	})
	p := newOA(srv.URL)
	if _, _, err := p.Complete(context.Background(), testReq); !errors.Is(err, ErrRefusal) {
		t.Errorf("content_filter: %v", err)
	}
	mode = "empty"
	if _, _, err := p.Complete(context.Background(), testReq); err == nil {
		t.Error("пустой choices — ошибка")
	}
	mode = "http"
	_, _, err := p.Complete(context.Background(), testReq)
	if err == nil || !strings.Contains(err.Error(), "llm http 503") || len(err.Error()) > 2200 {
		t.Errorf("http error: %d символов, %v", len(fmt.Sprint(err)), err != nil)
	}
}

func TestOpenAIStreamAndJSON(t *testing.T) {
	got := &captured{}
	srv := fakeServer(t, got, func(w http.ResponseWriter, r *http.Request) {
		if got.body["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			for _, line := range []string{
				`data: {"model":"m","choices":[{"delta":{"content":"Начни "}}]}`,
				`: keep-alive`,
				`data: not-json`,
				`data: {"model":"m","choices":[{"delta":{"content":"с SQL."}}]}`,
				`data: {"model":"m","choices":[],"usage":{"prompt_tokens":50,"completion_tokens":4}}`,
				`data: [DONE]`,
				`data: {"choices":[{"delta":{"content":"после DONE не читаем"}}]}`,
			} {
				fmt.Fprint(w, line+"\n\n")
			}
			return
		}
		fmt.Fprint(w, "{\"model\":\"m\",\"choices\":[{\"message\":{\"content\":\"Вот ответ:\\n```json\\n{\\\"ok\\\": true}\\n```\"},\"finish_reason\":\"stop\"}]}")
	})
	p := newOA(srv.URL)
	var deltas []string
	out, u, err := p.Stream(context.Background(), testReq, func(d string) error { deltas = append(deltas, d); return nil })
	if err != nil || out != "Начни с SQL." || len(deltas) != 2 || u.InputTokens != 50 || u.OutputTokens != 4 {
		t.Fatalf("stream out=%q deltas=%v usage=%+v err=%v", out, deltas, u, err)
	}
	if got.body["stream_options"] == nil {
		t.Error("stream_options.include_usage не передан")
	}
	stop := errors.New("клиент ушёл")
	if _, _, err := p.Stream(context.Background(), testReq, func(string) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("ошибка onDelta должна прерывать поток: %v", err)
	}
	raw, _, err := p.CompleteJSON(context.Background(), testReq, map[string]any{"type": "object"})
	if err != nil || string(raw) != `{"ok": true}` {
		t.Fatalf("json %s %v", raw, err)
	}
	if rf, _ := got.body["response_format"].(map[string]any); rf["type"] != "json_object" {
		t.Errorf("response_format %v", got.body["response_format"])
	}
	sys := got.body["messages"].([]any)[0].(map[string]any)["content"].(string)
	if !strings.Contains(sys, "JSON Schema") {
		t.Error("схема не попала в системный промпт")
	}
}

// --- Anthropic ---

func newAnthropicTest(url string, fallbacks bool) *Anthropic {
	a := NewAnthropic(config.LLMConfig{AnthropicModel: "claude-opus-5-5", AnthropicChatEffort: "medium", AnthropicPlanEffort: "high", AnthropicUseFallbacks: fallbacks})
	a.client = anthropic.NewClient(option.WithBaseURL(url), option.WithAPIKey("test-key"), option.WithMaxRetries(0))
	return a
}

func messageJSON(stop, text string) string {
	return fmt.Sprintf(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":%q}],"stop_reason":%q,"usage":{"input_tokens":10,"cache_read_input_tokens":900,"cache_creation_input_tokens":5,"output_tokens":20}}`, text, stop)
}

func TestAnthropicComplete(t *testing.T) {
	got := &captured{}
	stop := "end_turn"
	srv := fakeServer(t, got, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, messageJSON(stop, "Попробуй стажировку."))
	})
	a := newAnthropicTest(srv.URL, true)
	out, u, err := a.Complete(context.Background(), testReq)
	if err != nil || out != "Попробуй стажировку." {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if u.InputTokens != 915 || u.OutputTokens != 20 || u.Model != "claude-opus-5-5" {
		t.Fatalf("usage %+v (кэш должен входить во входные токены)", u)
	}
	if key := got.header.Get("X-Api-Key") + got.header.Get("Authorization"); got.path != "/v1/messages" || !strings.Contains(key, "test-key") {
		t.Fatalf("path %s; ключ из настроек теста не передан", got.path)
	}
	if !strings.Contains(got.header.Get("Anthropic-Beta"), "server-side-fallback") || got.body["fallbacks"] != "default" {
		t.Errorf("серверный фолбэк не включён: beta=%q fallbacks=%v", got.header.Get("Anthropic-Beta"), got.body["fallbacks"])
	}
	sys := got.body["system"].([]any)
	if len(sys) != 2 || sys[0].(map[string]any)["cache_control"] == nil || sys[1].(map[string]any)["cache_control"] != nil {
		t.Errorf("кэшироваться должна только статичная часть: %v", sys)
	}
	if oc := got.body["output_config"].(map[string]any); oc["effort"] != "medium" {
		t.Errorf("effort чата %v", oc)
	}
	if msgs := got.body["messages"].([]any); len(msgs) != 3 {
		t.Errorf("пустое сообщение должно быть пропущено: %d", len(msgs))
	}
	if got.body["max_tokens"].(float64) != 16000 {
		t.Errorf("max_tokens %v", got.body["max_tokens"])
	}

	stop = "refusal"
	if _, _, err := a.Complete(context.Background(), Request{SystemStatic: "s", Purpose: "plan", Messages: []Message{{Role: "user", Content: "x"}}}); !errors.Is(err, ErrRefusal) {
		t.Errorf("refusal: %v", err)
	}
	if oc := got.body["output_config"].(map[string]any); oc["effort"] != "high" {
		t.Errorf("effort плана %v", oc)
	}

	noFb := newAnthropicTest(srv.URL, false)
	stop = "end_turn"
	_, _, _ = noFb.Complete(context.Background(), testReq)
	if got.body["fallbacks"] != nil || strings.Contains(got.header.Get("Anthropic-Beta"), "fallback") {
		t.Error("фолбэк выключен в настройках, но передан")
	}
}

func TestAnthropicErrors(t *testing.T) {
	got := &captured{}
	code := 401
	srv := fakeServer(t, got, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		fmt.Fprint(w, `{"type":"error","error":{"type":"x","message":"nope"}}`)
	})
	a := newAnthropicTest(srv.URL, false)
	for c, want := range map[int]string{401: "auth error", 429: "rate limit", 529: "overloaded", 400: "api error (400)"} {
		code = c
		_, _, err := a.Complete(context.Background(), testReq)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%d: %v", c, err)
		}
	}
}

func sse(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range events {
		var probe struct{ Type string }
		_ = json.Unmarshal([]byte(e), &probe)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", probe.Type, e)
	}
}

func streamEvents(stop string, chunks ...string) []string {
	ev := []string{
		`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"usage":{"input_tokens":30,"output_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
	}
	for _, c := range chunks {
		b, _ := json.Marshal(c)
		ev = append(ev, fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%s}}`, b))
	}
	return append(ev,
		`{"type":"content_block_stop","index":0}`,
		fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":%q},"usage":{"output_tokens":12}}`, stop),
		`{"type":"message_stop"}`)
}

func TestAnthropicStreamAndJSON(t *testing.T) {
	got := &captured{}
	stop, chunks := "end_turn", []string{"Сначала ", "SQL, ", "потом Python."}
	srv := fakeServer(t, got, func(w http.ResponseWriter, r *http.Request) { sse(w, streamEvents(stop, chunks...)...) })
	a := newAnthropicTest(srv.URL, false)
	var deltas []string
	out, u, err := a.Stream(context.Background(), testReq, func(d string) error { deltas = append(deltas, d); return nil })
	if err != nil || out != "Сначала SQL, потом Python." || len(deltas) != 3 {
		t.Fatalf("stream out=%q deltas=%v err=%v", out, deltas, err)
	}
	if u.InputTokens != 30 || u.OutputTokens != 12 {
		t.Errorf("usage %+v", u)
	}
	if got.body["stream"] != true {
		t.Error("stream=true не передан")
	}

	stop = "refusal"
	if _, _, err := a.Stream(context.Background(), testReq, func(string) error { return nil }); !errors.Is(err, ErrRefusal) {
		t.Errorf("stream refusal: %v", err)
	}

	stop, chunks = "end_turn", []string{`{"trajectories":`, `[{"title":"Аналитик"}]}`}
	raw, _, err := a.CompleteJSON(context.Background(), testReq, map[string]any{"type": "object"})
	if err != nil || string(raw) != `{"trajectories":[{"title":"Аналитик"}]}` {
		t.Fatalf("json %s %v", raw, err)
	}
	if f, _ := got.body["output_config"].(map[string]any)["format"].(map[string]any); f["type"] != "json_schema" || f["schema"] == nil {
		t.Errorf("format %v", got.body["output_config"])
	}

	stop = "max_tokens"
	if _, _, err := a.CompleteJSON(context.Background(), testReq, map[string]any{"type": "object"}); err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Errorf("обрезанный JSON: %v", err)
	}
}

// --- обёртка с метриками и журналом ---

type usageLog struct{ rows []domain.LLMUsage }

func (l *usageLog) LogLLMUsage(_ context.Context, u domain.LLMUsage) { l.rows = append(l.rows, u) }

type stubProvider struct {
	out string
	err error
}

func (s stubProvider) Name() string { return "stub" }
func (s stubProvider) Complete(ctx context.Context, _ Request) (string, Usage, error) {
	if s.err == context.DeadlineExceeded {
		<-ctx.Done()
		return "", Usage{}, ctx.Err()
	}
	return s.out, Usage{InputTokens: 3, OutputTokens: 2}, s.err
}
func (s stubProvider) Stream(ctx context.Context, r Request, _ func(string) error) (string, Usage, error) {
	return s.Complete(ctx, r)
}
func (s stubProvider) CompleteJSON(context.Context, Request, map[string]any) (json.RawMessage, Usage, error) {
	return nil, Usage{}, ErrUnsupported
}

func TestInstrumented(t *testing.T) {
	log := &usageLog{}
	ok := &Instrumented{P: stubProvider{out: "ответ"}, Log: log}
	if out, _, err := ok.Complete(context.Background(), Request{Purpose: "chat", UserID: "u1"}); err != nil || out != "ответ" {
		t.Fatal(out, err)
	}
	empty := &Instrumented{P: stubProvider{out: "  "}, Log: log}
	if _, _, err := empty.Stream(context.Background(), Request{}, nil); !errors.Is(err, ErrEmpty) {
		t.Errorf("пустой ответ: %v", err)
	}
	slow := &Instrumented{P: stubProvider{err: context.DeadlineExceeded}, Log: log, Timeout: 20e6}
	if _, _, err := slow.Complete(context.Background(), Request{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("таймаут: %v", err)
	}
	if _, _, err := ok.CompleteJSON(context.Background(), Request{}, nil); !errors.Is(err, ErrUnsupported) {
		t.Error(err)
	}
	if len(log.rows) != 3 || !log.rows[0].OK || log.rows[0].UserID != "u1" || log.rows[1].OK || log.rows[1].Purpose != "" {
		t.Fatalf("журнал %+v (ErrUnsupported не пишется)", log.rows)
	}
	for err, want := range map[error]string{nil: "ok", context.Canceled: "canceled", ErrRefusal: "refusal", ErrEmpty: "empty", errors.New("x"): "error", fmt.Errorf("w: %w", context.DeadlineExceeded): "timeout"} {
		if got := outcome(err); got != want {
			t.Errorf("outcome(%v) = %s", err, got)
		}
	}
	if _, err := New(config.LLMConfig{Provider: "gpt-9000"}); err == nil {
		t.Error("неизвестный провайдер")
	}
	for _, name := range []string{"anthropic", "ollama", "mock", ""} {
		if p, err := New(config.LLMConfig{Provider: name}); err != nil || p.Name() == "" {
			t.Errorf("%q: %v", name, err)
		}
	}
	if _, err := ExtractJSON("нет json"); err == nil {
		t.Error("ExtractJSON без объекта")
	}
	if _, err := ExtractJSON("{не json}"); err == nil {
		t.Error("ExtractJSON с битым объектом")
	}
}
