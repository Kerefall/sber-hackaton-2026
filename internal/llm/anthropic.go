package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/pulse/career-assistant/internal/config"
)

// Anthropic — провайдер Claude через официальный Go SDK.
// Учётные данные берутся SDK автоматически: ANTHROPIC_API_KEY или профиль `ant auth login`.
type Anthropic struct {
	client      anthropic.Client
	model       string
	chatEffort  string
	planEffort  string
	useFallback bool
}

func NewAnthropic(cfg config.LLMConfig) *Anthropic {
	return &Anthropic{
		client:      anthropic.NewClient(),
		model:       cfg.AnthropicModel,
		chatEffort:  cfg.AnthropicChatEffort,
		planEffort:  cfg.AnthropicPlanEffort,
		useFallback: cfg.AnthropicUseFallbacks,
	}
}

func (a *Anthropic) Name() string { return "anthropic" }

func (a *Anthropic) params(req Request, defaultMax int) anthropic.BetaMessageNewParams {
	maxTokens := int64(req.MaxTokens)
	if maxTokens <= 0 {
		maxTokens = int64(defaultMax)
	}
	effort := req.Effort
	if effort == "" {
		effort = a.chatEffort
		if req.Purpose == "plan" {
			effort = a.planEffort
		}
	}
	system := []anthropic.BetaTextBlockParam{{
		Text: req.SystemStatic,
		// Статичная часть промпта одинакова для всех студентов — кэшируем её.
		CacheControl: anthropic.NewBetaCacheControlEphemeralParam(),
	}}
	if req.SystemDynamic != "" {
		system = append(system, anthropic.BetaTextBlockParam{Text: req.SystemDynamic})
	}
	msgs := make([]anthropic.BetaMessageParam, 0, len(req.Messages))
	for _, m := range req.Messages {
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		block := anthropic.NewBetaTextBlock(m.Content)
		if m.Role == "assistant" {
			msgs = append(msgs, anthropic.BetaMessageParam{OfAssistant: &anthropic.BetaAssistantMessageParam{
				Content: []anthropic.BetaContentBlockParamUnion{block},
			}})
			continue
		}
		msgs = append(msgs, anthropic.NewBetaUserMessage(block))
	}
	p := anthropic.BetaMessageNewParams{
		Model:        a.model,
		MaxTokens:    maxTokens,
		System:       system,
		Messages:     msgs,
		OutputConfig: anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffort(effort)},
	}
	if a.useFallback {
		// Серверный фолбэк: если модель отклонит запрос фильтрами безопасности,
		// API автоматически повторит его на подходящей модели.
		p.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
		p.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}
	return p
}

func usageOf(m *anthropic.BetaMessage) Usage {
	return Usage{Model: string(m.Model), InputTokens: m.Usage.InputTokens + m.Usage.CacheReadInputTokens + m.Usage.CacheCreationInputTokens, OutputTokens: m.Usage.OutputTokens}
}

func textOf(m *anthropic.BetaMessage) string {
	var sb strings.Builder
	for _, block := range m.Content {
		if t, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			sb.WriteString(t.Text)
		}
	}
	return sb.String()
}

func checkStop(m *anthropic.BetaMessage) error {
	if m.StopReason == anthropic.BetaStopReasonRefusal {
		return ErrRefusal
	}
	return nil
}

func wrapErr(err error) error {
	var apiErr *anthropic.Error
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case 401, 403:
			return fmt.Errorf("anthropic auth error (%d): проверьте ANTHROPIC_API_KEY или `ant auth login`: %w", apiErr.StatusCode, err)
		case 429:
			return fmt.Errorf("anthropic rate limit: %w", err)
		case 529, 500, 502, 503:
			return fmt.Errorf("anthropic overloaded (%d): %w", apiErr.StatusCode, err)
		default:
			return fmt.Errorf("anthropic api error (%d): %w", apiErr.StatusCode, err)
		}
	}
	return err
}

func (a *Anthropic) Complete(ctx context.Context, req Request) (string, Usage, error) {
	msg, err := a.client.Beta.Messages.New(ctx, a.params(req, 16000))
	if err != nil {
		return "", Usage{}, wrapErr(err)
	}
	u := usageOf(msg)
	if err := checkStop(msg); err != nil {
		return "", u, err
	}
	return textOf(msg), u, nil
}

func (a *Anthropic) Stream(ctx context.Context, req Request, onDelta func(string) error) (string, Usage, error) {
	stream := a.client.Beta.Messages.NewStreaming(ctx, a.params(req, 16000))
	defer stream.Close()
	msg := anthropic.BetaMessage{}
	var sb strings.Builder
	for stream.Next() {
		ev := stream.Current()
		if err := msg.Accumulate(ev); err != nil {
			return sb.String(), Usage{}, err
		}
		if d, ok := ev.AsAny().(anthropic.BetaRawContentBlockDeltaEvent); ok {
			if t, ok := d.Delta.AsAny().(anthropic.BetaTextDelta); ok && t.Text != "" {
				sb.WriteString(t.Text)
				if err := onDelta(t.Text); err != nil {
					return sb.String(), usageOf(&msg), err
				}
			}
		}
	}
	if err := stream.Err(); err != nil {
		return sb.String(), usageOf(&msg), wrapErr(err)
	}
	u := usageOf(&msg)
	if err := checkStop(&msg); err != nil {
		return sb.String(), u, err
	}
	return sb.String(), u, nil
}

func (a *Anthropic) CompleteJSON(ctx context.Context, req Request, schema map[string]any) (json.RawMessage, Usage, error) {
	p := a.params(req, 16000)
	p.OutputConfig.Format = anthropic.BetaJSONOutputFormatParam{Schema: schema}
	// Длинные структурированные ответы (траектории) получаем потоком, чтобы не упираться в HTTP-таймауты.
	stream := a.client.Beta.Messages.NewStreaming(ctx, p)
	defer stream.Close()
	msg := anthropic.BetaMessage{}
	for stream.Next() {
		if err := msg.Accumulate(stream.Current()); err != nil {
			return nil, Usage{}, err
		}
	}
	if err := stream.Err(); err != nil {
		return nil, usageOf(&msg), wrapErr(err)
	}
	u := usageOf(&msg)
	if err := checkStop(&msg); err != nil {
		return nil, u, err
	}
	if msg.StopReason == anthropic.BetaStopReasonMaxTokens {
		return nil, u, fmt.Errorf("structured output truncated by max_tokens")
	}
	raw, err := ExtractJSON(textOf(&msg))
	return raw, u, err
}
