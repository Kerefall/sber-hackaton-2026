package llm

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

// Mock — офлайн-провайдер для разработки, демо и тестов. Возвращает ответ,
// который сервис сформировал правилами (Request.Fallback), имитируя потоковую выдачу.
// Для структурированных задач возвращает ErrUnsupported — сервисы используют эвристики.
type Mock struct {
	Delay time.Duration
}

func NewMock() *Mock { return &Mock{Delay: 15 * time.Millisecond} }

func (m *Mock) Name() string { return "mock" }

func (m *Mock) reply(req Request) string {
	if req.Fallback != "" {
		return req.Fallback
	}
	return "Расскажи, пожалуйста, подробнее — мне важно понять, что тебе действительно интересно."
}

func (m *Mock) Complete(_ context.Context, req Request) (string, Usage, error) {
	out := m.reply(req)
	return out, Usage{Model: "mock", OutputTokens: int64(utf8.RuneCountInString(out) / 4)}, nil
}

func (m *Mock) Stream(ctx context.Context, req Request, onDelta func(string) error) (string, Usage, error) {
	out := m.reply(req)
	words := strings.SplitAfter(out, " ")
	for _, w := range words {
		if err := ctx.Err(); err != nil {
			return "", Usage{}, err
		}
		if err := onDelta(w); err != nil {
			return out, Usage{}, err
		}
		if m.Delay > 0 {
			time.Sleep(m.Delay)
		}
	}
	return out, Usage{Model: "mock", OutputTokens: int64(len(words))}, nil
}

func (m *Mock) CompleteJSON(context.Context, Request, map[string]any) (json.RawMessage, Usage, error) {
	return nil, Usage{}, ErrUnsupported
}
