// Package config загружает конфигурацию сервиса из переменных окружения.
package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	HTTPAddr          string
	DatabaseURL       string
	JWTSecret         string
	JWTTTL            time.Duration
	IntegrationKey    string // ключ для внешних систем (тесты soft skills, HR-системы)
	SeedOnStart       bool
	CORSOrigins       []string
	ChatRateLimit     int           // сообщений в минуту на пользователя
	GenerateRateLimit int           // генераций траекторий за 10 минут на пользователя
	WriteRateLimit    int           // оценок, итогов, обновлений плана, задач методиста за 10 минут
	MetricsToken      string        // если задан, /metrics требует Authorization: Bearer <token>
	NotifyInterval    time.Duration // период фоновых напоминаний и дайджеста; 0 — выключено
	RateLimitBackend  string        // postgres — общие лимиты для всех экземпляров; memory — в памяти процесса
	Telegram          TelegramConfig
	PublicURL         string // внешний адрес сервиса для ссылок (подписка на календарь)
	Production        bool   // APP_ENV=production: строгие проверки секретов, без демо-паролей
	SupportContacts   string

	LLM        LLMConfig
	Embeddings EmbeddingsConfig
}

// EmbeddingsConfig — семантический поиск по каталогу.
type EmbeddingsConfig struct {
	Provider    string // local | voyage | openai | off
	Model       string
	BaseURL     string
	APIKey      string
	Dim         int
	QueryPrefix string // например "query: " для моделей e5
	DocPrefix   string // например "passage: "
	MinScore    float64
	Timeout     time.Duration
}

type LLMConfig struct {
	// Provider: anthropic | openai | mock
	Provider string
	// MockDelay — пауза mock-модели между словами при потоковом ответе (имитация печати; 0 — для нагрузочных тестов)
	MockDelay time.Duration

	AnthropicModel        string
	AnthropicChatEffort   string
	AnthropicPlanEffort   string
	AnthropicUseFallbacks bool

	// OpenAI-совместимый API (YandexGPT, GigaChat через совместимый шлюз, vLLM, Ollama)
	OpenAIBaseURL string
	OpenAIAPIKey  string
	OpenAIModel   string

	// GigaChat (нативный API Сбера): ключ авторизации из личного кабинета, токен выдаёт OAuth.
	GigaChatAuthKey  string
	GigaChatScope    string
	GigaChatOAuthURL string
	GigaChatBaseURL  string
	GigaChatModel    string
	GigaChatCAFile   string // сертификат НУЦ Минцифры, если его нет в системном хранилище

	Timeout time.Duration
}

// TelegramConfig — бот для доставки уведомлений. Без токена доставка в Telegram выключена.
type TelegramConfig struct {
	BotToken      string
	APIURL        string        // для тестов и прокси
	WebhookURL    string        // если задан — обновления приходят вебхуком, иначе длинным опросом
	WebhookSecret string        // сверяется с заголовком X-Telegram-Bot-Api-Secret-Token
	SendInterval  time.Duration // как часто отправлять очередь
}

func Load() Config {
	return Config{
		HTTPAddr:          env("HTTP_ADDR", ":8080"),
		DatabaseURL:       env("DATABASE_URL", "postgres://pulse:pulse@localhost:5432/pulse?sslmode=disable"),
		JWTSecret:         env("JWT_SECRET", DevJWTSecret),
		JWTTTL:            envDuration("JWT_TTL", 72*time.Hour),
		IntegrationKey:    env("INTEGRATION_API_KEY", DevIntegrationKey),
		SeedOnStart:       envBool("SEED_ON_START", true),
		CORSOrigins:       strings.Split(env("CORS_ORIGINS", "*"), ","),
		ChatRateLimit:     envInt("CHAT_RATE_LIMIT", 20),
		GenerateRateLimit: envInt("GENERATE_RATE_LIMIT", 5),
		WriteRateLimit:    envInt("WRITE_RATE_LIMIT", 60),
		MetricsToken:      os.Getenv("METRICS_TOKEN"),
		NotifyInterval:    envDuration("NOTIFY_INTERVAL", 15*time.Minute),
		RateLimitBackend:  strings.ToLower(env("RATE_LIMIT_BACKEND", "postgres")),
		PublicURL:         strings.TrimRight(os.Getenv("PUBLIC_URL"), "/"),
		Telegram: TelegramConfig{
			BotToken:      os.Getenv("TELEGRAM_BOT_TOKEN"),
			APIURL:        env("TELEGRAM_API_URL", "https://api.telegram.org"),
			WebhookURL:    os.Getenv("TELEGRAM_WEBHOOK_URL"),
			WebhookSecret: os.Getenv("TELEGRAM_WEBHOOK_SECRET"),
			SendInterval:  envDuration("TELEGRAM_SEND_INTERVAL", 5*time.Second),
		},
		Production: strings.EqualFold(env("APP_ENV", "development"), "production"),
		SupportContacts: env("SUPPORT_CONTACTS",
			"Психологическая служба университета: psy@university.example, +7 (800) 000-00-00 (пн–пт 9:00–18:00). "+
				"Если вам прямо сейчас очень тяжело или есть угроза жизни — позвоните 112 или на бесплатный телефон доверия 8-800-2000-122."),
		LLM: LLMConfig{
			Provider:              env("LLM_PROVIDER", "mock"),
			MockDelay:             envDuration("MOCK_LLM_DELAY", 15*time.Millisecond),
			AnthropicModel:        env("ANTHROPIC_MODEL", "claude-opus-5-5"),
			AnthropicChatEffort:   env("ANTHROPIC_CHAT_EFFORT", "low"),
			AnthropicPlanEffort:   env("ANTHROPIC_PLAN_EFFORT", "high"),
			AnthropicUseFallbacks: envBool("ANTHROPIC_FALLBACKS", true),
			OpenAIBaseURL:         env("OPENAI_BASE_URL", "http://localhost:11434/v1"),
			OpenAIAPIKey:          env("OPENAI_API_KEY", ""),
			OpenAIModel:           env("OPENAI_MODEL", "qwen2.5:7b-instruct"),
			GigaChatAuthKey:       env("GIGACHAT_AUTH_KEY", ""),
			GigaChatScope:         env("GIGACHAT_SCOPE", "GIGACHAT_API_PERS"),
			GigaChatOAuthURL:      env("GIGACHAT_OAUTH_URL", "https://ngw.devices.sberbank.ru:9443/api/v2/oauth"),
			GigaChatBaseURL:       env("GIGACHAT_BASE_URL", "https://gigachat.devices.sberbank.ru/api/v1"),
			GigaChatModel:         env("GIGACHAT_MODEL", "GigaChat-2-Max"),
			GigaChatCAFile:        env("GIGACHAT_CA_FILE", ""),
			Timeout:               envDuration("LLM_TIMEOUT", 3*time.Minute),
		},
		Embeddings: loadEmbeddings(),
	}
}

// Default-значения секретов: годятся только для локальной разработки.
const (
	DevJWTSecret      = "dev-secret-change-me"
	DevIntegrationKey = "dev-integration-key"
)

// Problems возвращает небезопасные настройки. В production сервер с ними не запускается,
// в разработке они только выводятся предупреждением.
func (c Config) Problems() []string {
	var out []string
	if c.JWTSecret == DevJWTSecret || c.JWTSecret == "change-me-in-production" || len(c.JWTSecret) < 32 {
		out = append(out, "JWT_SECRET: задайте случайную строку длиной от 32 символов")
	}
	if c.IntegrationKey == DevIntegrationKey || len(c.IntegrationKey) < 24 {
		out = append(out, "INTEGRATION_API_KEY: задайте случайный ключ длиной от 24 символов")
	}
	if c.Telegram.WebhookURL != "" && len(c.Telegram.WebhookSecret) < 16 {
		out = append(out, "TELEGRAM_WEBHOOK_SECRET: для вебхука задайте секрет длиной от 16 символов")
	}
	if c.RateLimitBackend != "" && c.RateLimitBackend != "postgres" && c.RateLimitBackend != "memory" {
		out = append(out, "RATE_LIMIT_BACKEND: допустимо postgres или memory")
	}
	for _, o := range c.CORSOrigins {
		if strings.TrimSpace(o) == "*" {
			out = append(out, "CORS_ORIGINS=*: перечислите домены фронтенда")
			break
		}
	}
	return out
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	if v, ok := os.LookupEnv(key); ok {
		b, err := strconv.ParseBool(v)
		if err == nil {
			return b
		}
	}
	return def
}

func envInt(key string, def int) int {
	if v, ok := os.LookupEnv(key); ok {
		if i, err := strconv.Atoi(v); err == nil {
			return i
		}
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v, ok := os.LookupEnv(key); ok {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

func loadEmbeddings() EmbeddingsConfig {
	e := EmbeddingsConfig{
		Provider:    strings.ToLower(env("EMBEDDINGS_PROVIDER", "local")),
		Model:       env("EMBEDDINGS_MODEL", ""),
		Dim:         envInt("EMBEDDINGS_DIM", 0),
		QueryPrefix: env("EMBEDDINGS_QUERY_PREFIX", ""),
		DocPrefix:   env("EMBEDDINGS_DOC_PREFIX", ""),
		Timeout:     envDuration("EMBEDDINGS_TIMEOUT", 30*time.Second),
	}
	// порог сходства зависит от модели: у хэш-эмбеддингов косинусы заметно ниже
	defMin := 0.3
	switch e.Provider {
	case "voyage":
		e.APIKey = env("VOYAGE_API_KEY", env("EMBEDDINGS_API_KEY", ""))
		e.BaseURL = env("EMBEDDINGS_BASE_URL", "https://api.voyageai.com/v1")
	case "openai":
		e.APIKey = env("EMBEDDINGS_API_KEY", env("OPENAI_API_KEY", ""))
		e.BaseURL = env("EMBEDDINGS_BASE_URL", env("OPENAI_BASE_URL", "http://localhost:11434/v1"))
	default:
		defMin = 0.12
	}
	e.MinScore = envFloat("SEMANTIC_MIN_SCORE", defMin)
	return e
}

func envFloat(key string, def float64) float64 {
	if v, ok := os.LookupEnv(key); ok {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}
