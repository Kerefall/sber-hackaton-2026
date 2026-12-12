package llm

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/pulse/career-assistant/internal/config"
)

// NewGigaChat — нативный API GigaChat: формат запросов как у /chat/completions, но вместо
// постоянного ключа — токен на 30 минут, который выдаёт OAuth по ключу авторизации
// (заголовок Basic + RqUID + scope). Токен кешируется и обновляется за минуту до истечения.
// Персональные данные студента в запросы не попадают: промпт строится из профиля без ФИО и почты.
func NewGigaChat(cfg config.LLMConfig) (*OpenAICompatible, error) {
	client := &http.Client{Timeout: 0}
	if cfg.GigaChatCAFile != "" {
		pem, err := os.ReadFile(cfg.GigaChatCAFile)
		if err != nil {
			return nil, fmt.Errorf("gigachat ca: %w", err)
		}
		pool, _ := x509.SystemCertPool()
		if pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("gigachat ca: no certificates in %s", cfg.GigaChatCAFile)
		}
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	}
	ts := &gigaToken{authKey: cfg.GigaChatAuthKey, scope: cfg.GigaChatScope, url: cfg.GigaChatOAuthURL, http: client}
	return &OpenAICompatible{
		baseURL: strings.TrimRight(cfg.GigaChatBaseURL, "/"),
		model:   cfg.GigaChatModel,
		http:    client,
		name:    "gigachat",
		token:   ts.get,
	}, nil
}

type gigaToken struct {
	authKey, scope, url string
	http                *http.Client

	mu      sync.Mutex
	token   string
	expires time.Time
}

func (g *gigaToken) get(ctx context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.token != "" && time.Until(g.expires) > time.Minute {
		return g.token, nil
	}
	form := url.Values{"scope": {g.scope}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.url, strings.NewReader(form))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Basic "+g.authKey)
	req.Header.Set("RqUID", newRqUID())
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := g.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("gigachat oauth: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		// тело ответа не логируем целиком: в нём может быть эхо запроса
		return "", fmt.Errorf("gigachat oauth: http %d", resp.StatusCode)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresAt   int64  `json:"expires_at"` // миллисекунды Unix
	}
	if err := json.Unmarshal(body, &out); err != nil || out.AccessToken == "" {
		return "", fmt.Errorf("gigachat oauth: bad response")
	}
	g.token = out.AccessToken
	g.expires = time.UnixMilli(out.ExpiresAt)
	if out.ExpiresAt == 0 {
		g.expires = time.Now().Add(29 * time.Minute)
	}
	return g.token, nil
}

// newRqUID — UUID v4, который GigaChat требует в каждом запросе токена.
func newRqUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
