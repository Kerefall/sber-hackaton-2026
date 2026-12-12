// Package semantic — семантический поиск по каталогу платформы: эмбеддинги,
// векторное хранилище (pgvector или память) и гибридное ранжирование.
package semantic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// InputType — тип текста: асимметричные модели (Voyage, e5) кодируют запрос и документ по-разному.
type InputType string

const (
	Query    InputType = "query"
	Document InputType = "document"
)

// Embedder превращает тексты в векторы. Векторы возвращаются L2-нормированными.
type Embedder interface {
	Embed(ctx context.Context, texts []string, kind InputType) ([][]float32, error)
	// Model — идентификатор модели; векторы разных моделей никогда не смешиваются.
	Model() string
	// BatchSize — сколько текстов отправлять за один запрос.
	BatchSize() int
}

type Config struct {
	Provider    string // local | voyage | openai | off
	Model       string
	BaseURL     string
	APIKey      string
	Dim         int // для local — размерность хэш-пространства; для voyage — output_dimension (0 = по умолчанию)
	QueryPrefix string
	DocPrefix   string
	Timeout     time.Duration
}

var ErrDisabled = errors.New("семантический поиск выключен")

// NewEmbedder создаёт провайдера эмбеддингов по конфигурации.
func NewEmbedder(cfg Config) (Embedder, error) {
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	switch strings.ToLower(cfg.Provider) {
	case "", "local":
		return NewLocal(cfg.Dim), nil
	case "voyage":
		if cfg.APIKey == "" {
			return nil, fmt.Errorf("EMBEDDINGS_PROVIDER=voyage: не задан VOYAGE_API_KEY")
		}
		model := cfg.Model
		if model == "" {
			model = "voyage-3.5"
		}
		base := cfg.BaseURL
		if base == "" {
			base = "https://api.voyageai.com/v1"
		}
		return &httpEmbedder{kind: "voyage", base: strings.TrimRight(base, "/"), key: cfg.APIKey, model: model, dim: cfg.Dim,
			http: &http.Client{Timeout: cfg.Timeout}, batch: 128}, nil
	case "openai":
		if cfg.Model == "" {
			return nil, fmt.Errorf("EMBEDDINGS_PROVIDER=openai: не задан EMBEDDINGS_MODEL (например bge-m3 в Ollama)")
		}
		return &httpEmbedder{kind: "openai", base: strings.TrimRight(cfg.BaseURL, "/"), key: cfg.APIKey, model: cfg.Model,
			qPrefix: cfg.QueryPrefix, dPrefix: cfg.DocPrefix, http: &http.Client{Timeout: cfg.Timeout}, batch: 64}, nil
	case "off", "none", "disabled":
		return nil, ErrDisabled
	}
	return nil, fmt.Errorf("неизвестный EMBEDDINGS_PROVIDER %q (ожидается local, voyage, openai или off)", cfg.Provider)
}

// httpEmbedder — Voyage AI (/v1/embeddings с input_type) и любой OpenAI-совместимый /embeddings
// (Ollama, vLLM, LM Studio, OpenAI, шлюзы к YandexGPT/GigaChat).
type httpEmbedder struct {
	kind             string
	base, key, model string
	qPrefix, dPrefix string
	dim              int
	batch            int
	http             *http.Client
}

func (h *httpEmbedder) Model() string {
	if h.dim > 0 {
		return fmt.Sprintf("%s:%s:%d", h.kind, h.model, h.dim)
	}
	return h.kind + ":" + h.model
}

func (h *httpEmbedder) BatchSize() int { return h.batch }

func (h *httpEmbedder) Embed(ctx context.Context, texts []string, kind InputType) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	body := map[string]any{"model": h.model}
	in := texts
	if h.kind == "voyage" {
		body["input_type"] = string(kind)
		if h.dim > 0 {
			body["output_dimension"] = h.dim
		}
	} else if p := h.prefix(kind); p != "" {
		in = make([]string, len(texts))
		for i, t := range texts {
			in[i] = p + t
		}
	}
	body["input"] = in
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.base+"/embeddings", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if h.key != "" {
		req.Header.Set("Authorization", "Bearer "+h.key)
	}
	resp, err := h.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s embeddings: %w", h.kind, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s embeddings: HTTP %d: %s", h.kind, resp.StatusCode, truncate(string(raw), 300))
	}
	var out struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
			Index     int       `json:"index"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%s embeddings: разбор ответа: %w", h.kind, err)
	}
	if len(out.Data) != len(texts) {
		return nil, fmt.Errorf("%s embeddings: ожидалось %d векторов, получено %d", h.kind, len(texts), len(out.Data))
	}
	vecs := make([][]float32, len(texts))
	for _, d := range out.Data {
		if d.Index < 0 || d.Index >= len(vecs) {
			return nil, fmt.Errorf("%s embeddings: некорректный index %d", h.kind, d.Index)
		}
		vecs[d.Index] = Normalize(d.Embedding)
	}
	return vecs, nil
}

func (h *httpEmbedder) prefix(kind InputType) string {
	if kind == Query {
		return h.qPrefix
	}
	return h.dPrefix
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
