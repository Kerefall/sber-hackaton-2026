// Package service — бизнес-логика: профиль, каталог, диалог, траектории, аналитика.
package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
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
	instanceID   string   // для аренды бесед между экземплярами
	activeUsers  sync.Map // id пользователя → когда проверено, что он существует
	limiter      limiter  // сообщения в чате
	genLimiter   limiter  // генерация траекторий и черновиков задач
	writeLimiter limiter  // оценки, итоги, обновление плана, задачи методиста
	loginLimiter limiter  // попытки входа на один email

	exps expCache // запущенные A/B-эксперименты промптов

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
	return &Service{store: store, llm: provider, cfg: cfg, log: log, instanceID: randomToken(),
		limiter:      mk("chat", cfg.ChatRateLimit, time.Minute),
		genLimiter:   mk("generate", cfg.GenerateRateLimit, 10*time.Minute),
		writeLimiter: mk("write", cfg.WriteRateLimit, 10*time.Minute),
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
	ratings, err := s.store.CatalogRatings(ctx)
	if err != nil {
		return nil, err
	}
	rm := make(map[string]matching.Rating, len(ratings))
	for _, r := range ratings {
		rm[r.Kind+":"+r.ID] = matching.Rating{Likes: r.Likes, Dislikes: r.Dislikes}
	}
	c.SetRatings(rm)
	if err := s.reloadSkillBank(ctx); err != nil {
		s.log.Warn("skill bank reload", "err", err) // банк остаётся прежним
	}
	s.catalog.Store(c)
	if s.sem != nil {
		s.sem.TriggerSync(c) // инкрементально: пересчитываются только изменённые элементы
	}
	return c, nil
}

const (
	sessionLeaseTTL  = 60 * time.Second // продлевается, пока ответ готовится
	sessionLeaseWait = 30 * time.Second // сколько ждать, пока другой экземпляр закончит
)

// lockSession не даёт обрабатывать две реплики одной беседы одновременно — ни на этом
// экземпляре (мьютекс), ни на разных (аренда беседы в PostgreSQL).
func (s *Service) lockSession(ctx context.Context, id string) (func(), error) {
	v, _ := s.sessMu.LoadOrStore(id, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	if s.store == nil {
		return mu.Unlock, nil
	}
	owner := s.instanceID + ":" + randomToken()
	deadline := time.Now().Add(sessionLeaseWait)
	for {
		ok, err := s.store.AcquireSessionLease(ctx, id, owner, sessionLeaseTTL)
		if err != nil {
			mu.Unlock()
			return nil, err
		}
		if ok {
			break
		}
		if time.Now().After(deadline) {
			mu.Unlock()
			return nil, fmt.Errorf("%w: предыдущее сообщение в этой беседе ещё обрабатывается — повтори через несколько секунд", domain.ErrConflict)
		}
		select {
		case <-ctx.Done():
			mu.Unlock()
			return nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	stop := make(chan struct{})
	go func() { // продлеваем аренду, пока ответ готовится (LLM может думать дольше срока)
		t := time.NewTicker(sessionLeaseTTL / 3)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				if _, err := s.store.RenewSessionLease(rctx, id, owner, sessionLeaseTTL); err != nil {
					s.log.Warn("chat lease renew failed", "err", err)
				}
				cancel()
			}
		}
	}()
	return func() {
		close(stop)
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.store.ReleaseSessionLease(rctx, id, owner); err != nil {
			s.log.Warn("chat lease release failed", "err", err) // истечёт сама через sessionLeaseTTL
		}
		mu.Unlock()
	}, nil
}

func randomToken() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Service) LLMName() string { return s.llm.Name() }

func (s *Service) Ping(ctx context.Context) error { return s.store.Ping(ctx) }

func ensureOwner(ownerID, userID string, role domain.UserRole) error {
	if ownerID == userID || role == domain.RoleAdmin || role == domain.RoleCurator {
		return nil
	}
	return domain.ErrForbidden
}
