package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/pulse/career-assistant/internal/config"
)

// OpenAICompatible — провайдер для любых API в формате /v1/chat/completions:
// YandexGPT (OpenAI-совместимый эндпоинт), GigaChat через шлюз, vLLM, Ollama, LM Studio.
type OpenAICompatible struct {
	baseURL string
	apiKey  string
	model   string
	http    *http.Client
	name    string
	// token — источник короткоживущего токена (GigaChat); nil — статический apiKey.
	token func(ctx context.Context) (string, error)
}

func NewOpenAICompatible(cfg config.LLMConfig) *OpenAICompatible {
	return &OpenAICompatible{
		baseURL: strings.TrimRight(cfg.OpenAIBaseURL, "/"),
		apiKey:  cfg.OpenAIAPIKey,
		model:   cfg.OpenAIModel,
		http:    &http.Client{},
	}
}

func (o *OpenAICompatible) Name() string {
	if o.name != "" {
		return o.name
	}
	return "openai-compatible"
}

type oaMsg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type oaReq struct {
	Model          string         `json:"model"`
	Messages       []oaMsg        `json:"messages"`
	MaxTokens      int            `json:"max_tokens,omitempty"`
	Stream         bool           `json:"stream"`
	ResponseFormat map[string]any `json:"response_format,omitempty"`
	StreamOptions  map[string]any `json:"stream_options,omitempty"`
}

type oaUsage struct {
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
}

func (o *OpenAICompatible) build(req Request, stream bool) oaReq {
	msgs := []oaMsg{{Role: "system", Content: joinSystem(req)}}
	for _, m := range req.Messages {
		msgs = append(msgs, oaMsg{Role: m.Role, Content: m.Content})
	}
	r := oaReq{Model: o.model, Messages: msgs, MaxTokens: req.MaxTokens, Stream: stream}
	if r.MaxTokens == 0 {
		r.MaxTokens = 4000
	}
	if stream {
		r.StreamOptions = map[string]any{"include_usage": true}
	}
	return r
}

func (o *OpenAICompatible) do(ctx context.Context, body oaReq) (*http.Response, error) {
	b, _ := json.Marshal(body)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/chat/completions", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	switch {
	case o.token != nil:
		tok, err := o.token(ctx)
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Authorization", "Bearer "+tok)
	case o.apiKey != "":
		httpReq.Header.Set("Authorization", "Bearer "+o.apiKey)
	}
	resp, err := o.http.Do(httpReq)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, fmt.Errorf("llm http %d: %s", resp.StatusCode, string(msg))
	}
	return resp, nil
}

func (o *OpenAICompatible) Complete(ctx context.Context, req Request) (string, Usage, error) {
	return o.complete(ctx, o.build(req, false))
}

func (o *OpenAICompatible) complete(ctx context.Context, body oaReq) (string, Usage, error) {
	resp, err := o.do(ctx, body)
	if err != nil {
		return "", Usage{}, err
	}
	defer resp.Body.Close()
	var out struct {
		Model   string `json:"model"`
		Choices []struct {
			Message      oaMsg  `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage oaUsage `json:"usage"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", Usage{}, err
	}
	u := Usage{Model: out.Model, InputTokens: out.Usage.PromptTokens, OutputTokens: out.Usage.CompletionTokens}
	if len(out.Choices) == 0 {
		return "", u, fmt.Errorf("empty choices")
	}
	if out.Choices[0].FinishReason == "content_filter" {
		return "", u, ErrRefusal
	}
	return out.Choices[0].Message.Content, u, nil
}

func (o *OpenAICompatible) Stream(ctx context.Context, req Request, onDelta func(string) error) (string, Usage, error) {
	resp, err := o.do(ctx, o.build(req, true))
	if err != nil {
		return "", Usage{}, err
	}
	defer resp.Body.Close()
	var sb strings.Builder
	var u Usage
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Model   string `json:"model"`
			Choices []struct {
				Delta        oaMsg  `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Usage *oaUsage `json:"usage"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		u.Model = chunk.Model
		if chunk.Usage != nil {
			u.InputTokens, u.OutputTokens = chunk.Usage.PromptTokens, chunk.Usage.CompletionTokens
		}
		for _, c := range chunk.Choices {
			if c.FinishReason == "content_filter" {
				return sb.String(), u, ErrRefusal
			}
			if c.Delta.Content != "" {
				sb.WriteString(c.Delta.Content)
				if err := onDelta(c.Delta.Content); err != nil {
					return sb.String(), u, err
				}
			}
		}
	}
	return sb.String(), u, sc.Err()
}

func (o *OpenAICompatible) CompleteJSON(ctx context.Context, req Request, schema map[string]any) (json.RawMessage, Usage, error) {
	schemaJSON, _ := json.Marshal(schema)
	req.SystemDynamic += "\n\nОтветь ТОЛЬКО валидным JSON-объектом без пояснений, строго по JSON Schema:\n" + string(schemaJSON)
	body := o.build(req, false)
	body.ResponseFormat = map[string]any{"type": "json_object"}
	text, u, err := o.complete(ctx, body)
	if err != nil {
		return nil, u, err
	}
	raw, err := ExtractJSON(text)
	return raw, u, err
}
