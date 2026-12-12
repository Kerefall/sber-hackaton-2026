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
	limiter      limiter // сообщения в чате
	genLimiter   limiter // генерация траекторий
	loginLimiter limiter // попытки входа на один email

	tg    tgAPI  // Telegram-бот; nil — доставка в Telegram выключена
	tgBot string // имя бота без @
}

func New(store *storage.Store, provider llm.Provider, cfg config.Config, log *slog.Logger) *Service {
	mk := func(name string, limit int, window time.Duration) limiter {
		mem := newRateLimiter(limit, window).named(name)
		if cfg.RateLimitBackend == "memory" || store == nil {
			return mem
		}
		return newPGLimiter(store, name, limit, window, mem, log)
	}
	return &Service{store: store, llm: provider, cfg: cfg, log: log,
		limiter:      mk("chat", cfg.ChatRateLimit, time.Minute),
		genLimiter:   mk("generate", cfg.GenerateRateLimit, 10*time.Minute),
		loginLimiter: mk("login", 10, 10*time.Minute),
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

func ensureOwner(ownerID, userID string, role domain.UserRole) error {
	if ownerID == userID || role == domain.RoleAdmin || role == domain.RoleCurator {
		return nil
	}
	return domain.ErrForbidden
}
