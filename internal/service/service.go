// Package service — бизнес-логика: профиль, каталог, диалог, траектории, аналитика.
package service

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pulse/career-assistant/internal/config"
	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/llm"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/metrics"
	"github.com/pulse/career-assistant/internal/semantic"
	"github.com/pulse/career-assistant/internal/storage"
)

type Service struct {
	store *storage.Store
	llm   llm.Provider
	cfg   config.Config
	log   *slog.Logger

	catalog atomic.Pointer[matching.Catalog]
	sem     *semantic.Engine // nil — семантический поиск выключен

	// блокировки на сессию, чтобы два сообщения одной сессии не обрабатывались параллельно
	sessMu       sync.Map
	limiter      *rateLimiter // сообщения в чате
	genLimiter   *rateLimiter // генерация траекторий
	loginLimiter *rateLimiter // попытки входа на один email
}

func New(store *storage.Store, provider llm.Provider, cfg config.Config, log *slog.Logger) *Service {
	return &Service{store: store, llm: provider, cfg: cfg, log: log,
		limiter:      newRateLimiter(cfg.ChatRateLimit, time.Minute).named("chat"),
		genLimiter:   newRateLimiter(cfg.GenerateRateLimit, 10*time.Minute).named("generate"),
		loginLimiter: newRateLimiter(10, 10*time.Minute).named("login"),
	}
}

// Catalog возвращает актуальный снимок каталога (перечитывается после изменений и раз в 5 минут).
func (s *Service) Catalog(ctx context.Context) (*matching.Catalog, error) {
	if c := s.catalog.Load(); c != nil && time.Since(c.LoadedAt) < 5*time.Minute {
		return c, nil
	}
	return s.ReloadCatalog(ctx)
}

func (s *Service) ReloadCatalog(ctx context.Context) (*matching.Catalog, error) {
	skills, err := s.store.ListSkills(ctx)
	if err != nil {
		return nil, err
	}
	roles, err := s.store.ListRoles(ctx)
	if err != nil {
		return nil, err
	}
	courses, err := s.store.ListCourses(ctx)
	if err != nil {
		return nil, err
	}
	events, err := s.store.ListEvents(ctx, time.Now())
	if err != nil {
		return nil, err
	}
	vacancies, err := s.store.ListVacancies(ctx)
	if err != nil {
		return nil, err
	}
	c := matching.NewCatalog(skills, roles, courses, events, vacancies)
	s.catalog.Store(c)
	if s.sem != nil {
		s.sem.TriggerSync(c) // инкрементально: пересчитываются только изменённые элементы
	}
	return c, nil
}

func (s *Service) lockSession(id string) func() {
	v, _ := s.sessMu.LoadOrStore(id, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (s *Service) LLMName() string { return s.llm.Name() }

func (s *Service) Ping(ctx context.Context) error { return s.store.Ping(ctx) }

// ---------- rate limiting ----------

type rateLimiter struct {
	name   string // метка в pulse_rate_limited_total
	mu     sync.Mutex
	limit  int
	window time.Duration
	hits   map[string][]time.Time
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{name: "other", limit: limit, window: window, hits: map[string][]time.Time{}}
}

func (r *rateLimiter) named(name string) *rateLimiter {
	r.name = name
	return r
}

func (r *rateLimiter) Allow(key string) bool {
	if r.limit <= 0 {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	h := r.hits[key]
	i := 0
	for i < len(h) && now.Sub(h[i]) > r.window {
		i++
	}
	h = h[i:]
	if len(h) == 0 {
		delete(r.hits, key) // не копим ключи неактивных пользователей
	}
	if len(h) >= r.limit {
		r.hits[key] = h
		metrics.RateLimited.Inc(r.name)
		return false
	}
	r.hits[key] = append(h, now)
	return true
}

func ensureOwner(ownerID, userID string, role domain.UserRole) error {
	if ownerID == userID || role == domain.RoleAdmin || role == domain.RoleCurator {
		return nil
	}
	return domain.ErrForbidden
}
