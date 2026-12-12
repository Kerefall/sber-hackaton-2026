package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pulse/career-assistant/internal/metrics"
)

// limiter ограничивает число действий по ключу (пользователь, email) в скользящем окне.
type limiter interface {
	Allow(ctx context.Context, key string) bool
}

// ---------- в памяти процесса ----------

// rateLimiter — лимит в памяти одного экземпляра. Используется при RATE_LIMIT_BACKEND=memory
// и как запасной вариант, когда база недоступна.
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

func (r *rateLimiter) Allow(_ context.Context, key string) bool {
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

// ---------- общий для всех экземпляров (PostgreSQL) ----------

type rateStore interface {
	RateHit(ctx context.Context, bucket, keyHash string, limit int, window time.Duration) (bool, error)
	PurgeRateLimits(ctx context.Context, olderThan time.Duration) (int64, error)
}

// pgLimiter хранит окно в PostgreSQL: несколько экземпляров сервиса за балансировщиком делят
// один лимит, и студент не получает «по 20 сообщений на каждый сервер».
type pgLimiter struct {
	name     string
	limit    int
	window   time.Duration
	store    rateStore
	fallback *rateLimiter
	log      *slog.Logger

	lastPurge atomic.Int64 // unix-время последней очистки
	lastWarn  atomic.Int64
}

func newPGLimiter(store rateStore, name string, limit int, window time.Duration, fallback *rateLimiter, log *slog.Logger) *pgLimiter {
	return &pgLimiter{name: name, limit: limit, window: window, store: store, fallback: fallback, log: log}
}

// purgeEvery — как часто удалять ключи без активности; purgeAfter — сколько ключ хранится после последнего запроса.
const (
	purgeEvery = 10 * time.Minute
	purgeAfter = 24 * time.Hour
)

func (p *pgLimiter) Allow(ctx context.Context, key string) bool {
	if p.limit <= 0 {
		return true
	}
	// короткий таймаут: лимит не должен заметно задерживать запрос
	qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	ok, err := p.store.RateHit(qctx, p.name, hashKey(p.name, key), p.limit, p.window)
	if err != nil {
		// база недоступна — считаем в памяти этого экземпляра, чтобы не отключать защиту целиком
		if now := time.Now().Unix(); now-p.lastWarn.Load() > 60 {
			p.lastWarn.Store(now)
			if p.log != nil {
				p.log.Warn("rate limit: database unavailable, using in-memory limit", "limiter", p.name, "err", err)
			}
		}
		return p.fallback.Allow(ctx, key)
	}
	if !ok {
		metrics.RateLimited.Inc(p.name)
	}
	p.maybePurge()
	return ok
}

func (p *pgLimiter) maybePurge() {
	now := time.Now().Unix()
	last := p.lastPurge.Load()
	if now-last < int64(purgeEvery/time.Second) || !p.lastPurge.CompareAndSwap(last, now) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if n, err := p.store.PurgeRateLimits(ctx, purgeAfter); err != nil && p.log != nil {
			p.log.Warn("rate limit purge failed", "err", err)
		} else if n > 0 && p.log != nil {
			p.log.Debug("rate limit keys purged", "count", n)
		}
	}()
}

// hashKey — ключ в базе хранится хешем: для входа это email, сам адрес в таблицу не попадает.
func hashKey(bucket, key string) string {
	sum := sha256.Sum256([]byte(bucket + "\x00" + key))
	return hex.EncodeToString(sum[:16])
}

// allowWrite — лимит на записи, которые не стоят вызова LLM, но растят таблицы (оценки, итоги, обновления плана).
func (s *Service) allowWrite(ctx context.Context, userID string) bool {
	return s.writeLimiter == nil || s.writeLimiter.Allow(ctx, userID)
}

// allowGenerate — лимит на дорогие обращения к LLM.
func (s *Service) allowGenerate(ctx context.Context, userID string) bool {
	return s.genLimiter == nil || s.genLimiter.Allow(ctx, userID)
}
