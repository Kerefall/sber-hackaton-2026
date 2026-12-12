// Package llm — абстракция над LLM-провайдерами (Anthropic Claude, OpenAI-совместимые API, mock).
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/config"
	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/metrics"
)

var (
	// ErrRefusal — модель отказалась отвечать (сработали фильтры безопасности).
	ErrRefusal = errors.New("llm refused")
	// ErrUnsupported — провайдер не поддерживает операцию (mock для JSON), нужно использовать правила.
	ErrUnsupported = errors.New("llm operation unsupported")
	// ErrEmpty — модель вернула пустой ответ.
	ErrEmpty = errors.New("llm returned empty response")
)

type Message struct {
	Role    string `json:"role"` // user | assistant
	Content string `json:"content"`
}

type Request struct {
	// SystemStatic — неизменяемая часть системного промпта (кэшируется провайдером).
	SystemStatic string
	// SystemDynamic — контекст конкретного студента и каталога.
	SystemDynamic string
	Messages      []Message
	MaxTokens     int
	Purpose       string // chat | roleplay | extract | plan | summary
	Effort        string // low | medium | high — подсказка провайдеру
	UserID        string
	// Fallback — ответ, сформированный правилами. Возвращается mock-провайдером
	// и используется сервисами при ошибке LLM.
	Fallback string
}

type Usage struct {
	Model        string
	InputTokens  int64
	OutputTokens int64
}

type Provider interface {
	Name() string
	Complete(ctx context.Context, req Request) (string, Usage, error)
	Stream(ctx context.Context, req Request, onDelta func(string) error) (string, Usage, error)
	// CompleteJSON возвращает JSON, соответствующий schema.
	CompleteJSON(ctx context.Context, req Request, schema map[string]any) (json.RawMessage, Usage, error)
}

// UsageLogger сохраняет статистику обращений к LLM.
type UsageLogger interface {
	LogLLMUsage(ctx context.Context, u domain.LLMUsage)
}

func New(cfg config.LLMConfig) (Provider, error) {
	switch strings.ToLower(cfg.Provider) {
	case "anthropic", "claude":
		return NewAnthropic(cfg), nil
	case "gigachat":
		if cfg.GigaChatAuthKey == "" {
			// без ключа — GigaChat через OpenAI-совместимый шлюз (OPENAI_BASE_URL)
			return NewOpenAICompatible(cfg), nil
		}
		return NewGigaChat(cfg)
	case "openai", "openai-compatible", "yandexgpt", "ollama":
		return NewOpenAICompatible(cfg), nil
	case "mock", "":
		m := NewMock()
		m.Delay = cfg.MockDelay
		return m, nil
	default:
		return nil, fmt.Errorf("unknown LLM_PROVIDER %q", cfg.Provider)
	}
}

// Instrumented оборачивает провайдера: таймаут + журнал токенов/латентности.
type Instrumented struct {
	P       Provider
	Log     UsageLogger
	Timeout time.Duration
}

func (i *Instrumented) Name() string { return i.P.Name() }

func (i *Instrumented) record(req Request, u Usage, start time.Time, err error) {
	if errors.Is(err, ErrUnsupported) {
		return
	}
	purpose := req.Purpose
	if purpose == "" {
		purpose = "other"
	}
	metrics.LLMRequests.Inc(i.P.Name(), purpose, outcome(err))
	metrics.LLMDuration.Since(start, i.P.Name(), purpose)
	metrics.LLMTokens.Add(float64(u.InputTokens), i.P.Name(), "input")
	metrics.LLMTokens.Add(float64(u.OutputTokens), i.P.Name(), "output")
	if i.Log == nil {
		return
	}
	i.Log.LogLLMUsage(context.Background(), domain.LLMUsage{
		Provider: i.P.Name(), Model: u.Model, Purpose: req.Purpose, InputTokens: u.InputTokens,
		OutputTokens: u.OutputTokens, LatencyMS: time.Since(start).Milliseconds(), UserID: req.UserID, OK: err == nil,
	})
}

func outcome(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, ErrEmpty):
		return "empty"
	case errors.Is(err, ErrRefusal):
		return "refusal"
	default:
		return "error"
	}
}

func (i *Instrumented) ctx(ctx context.Context) (context.Context, context.CancelFunc) {
	if i.Timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, i.Timeout)
}

func (i *Instrumented) Complete(ctx context.Context, req Request) (string, Usage, error) {
	ctx, cancel := i.ctx(ctx)
	defer cancel()
	start := time.Now()
	req = ScrubRequest(req) // персональные данные в модель не уходят
	out, u, err := i.P.Complete(ctx, req)
	if err == nil && strings.TrimSpace(out) == "" {
		err = ErrEmpty
	}
	i.record(req, u, start, err)
	return out, u, err
}

func (i *Instrumented) Stream(ctx context.Context, req Request, onDelta func(string) error) (string, Usage, error) {
	ctx, cancel := i.ctx(ctx)
	defer cancel()
	start := time.Now()
	req = ScrubRequest(req) // персональные данные в модель не уходят
	out, u, err := i.P.Stream(ctx, req, onDelta)
	if err == nil && strings.TrimSpace(out) == "" {
		// пустой ответ (бывает у локальных моделей) считаем сбоем — сработает ответ правилами
		err = ErrEmpty
	}
	i.record(req, u, start, err)
	return out, u, err
}

func (i *Instrumented) CompleteJSON(ctx context.Context, req Request, schema map[string]any) (json.RawMessage, Usage, error) {
	ctx, cancel := i.ctx(ctx)
	defer cancel()
	start := time.Now()
	req = ScrubRequest(req) // персональные данные в модель не уходят
	out, u, err := i.P.CompleteJSON(ctx, req, schema)
	i.record(req, u, start, err)
	return out, u, err
}

// ExtractJSON вырезает JSON-объект из текста (для моделей без строгого structured output).
func ExtractJSON(s string) (json.RawMessage, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start < 0 || end <= start {
		return nil, fmt.Errorf("no json object in model output")
	}
	raw := json.RawMessage(s[start : end+1])
	if !json.Valid(raw) {
		return nil, fmt.Errorf("invalid json in model output")
	}
	return raw, nil
}

func joinSystem(req Request) string {
	if req.SystemDynamic == "" {
		return req.SystemStatic
	}
	return req.SystemStatic + "\n\n" + req.SystemDynamic
}
