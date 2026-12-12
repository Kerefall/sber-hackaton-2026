package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestRateLimiter(t *testing.T) {
	ctx := context.Background()
	r := newRateLimiter(2, 50*time.Millisecond)
	if !r.Allow(ctx, "a") || !r.Allow(ctx, "a") || r.Allow(ctx, "a") {
		t.Fatal("third hit in window must be rejected")
	}
	if !r.Allow(ctx, "b") {
		t.Fatal("keys are independent")
	}
	time.Sleep(60 * time.Millisecond)
	if !r.Allow(ctx, "a") {
		t.Fatal("window must expire")
	}
	r.hits["idle"] = []time.Time{time.Now().Add(-time.Hour)}
	r.Allow(ctx, "idle")
	if len(r.hits["idle"]) != 1 {
		t.Fatal("expired hits must be dropped")
	}
}

// fakeRateStore — общий счётчик, как если бы два экземпляра сервиса ходили в одну базу.
type fakeRateStore struct {
	mu     sync.Mutex
	counts map[string]int
	fail   bool
	purged int
	keys   []string
}

func (f *fakeRateStore) RateHit(_ context.Context, bucket, key string, limit int, _ time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return true, errors.New("connection refused")
	}
	f.keys = append(f.keys, key)
	k := bucket + "/" + key
	if f.counts[k] >= limit {
		return false, nil
	}
	f.counts[k]++
	return true, nil
}

func (f *fakeRateStore) PurgeRateLimits(context.Context, time.Duration) (int64, error) {
	f.mu.Lock()
	f.purged++
	f.mu.Unlock()
	return 0, nil
}

func TestPGLimiterSharedAcrossInstances(t *testing.T) {
	ctx := context.Background()
	db := &fakeRateStore{counts: map[string]int{}}
	a := newPGLimiter(db, "chat", 3, time.Minute, newRateLimiter(3, time.Minute), nil)
	b := newPGLimiter(db, "chat", 3, time.Minute, newRateLimiter(3, time.Minute), nil)
	allowed := 0
	for i := 0; i < 4; i++ {
		if a.Allow(ctx, "u1") {
			allowed++
		}
		if b.Allow(ctx, "u1") {
			allowed++
		}
	}
	if allowed != 3 {
		t.Fatalf("два экземпляра пропустили %d запросов при общем лимите 3", allowed)
	}
	for _, k := range db.keys {
		if k == "u1" || len(k) != 32 {
			t.Fatalf("ключ должен храниться хешем, получили %q", k)
		}
	}
	if hashKey("login", "a@b.c") == hashKey("chat", "a@b.c") {
		t.Fatal("одинаковый ключ в разных лимитах не должен совпадать")
	}
}

func TestPGLimiterFallsBackToMemory(t *testing.T) {
	ctx := context.Background()
	db := &fakeRateStore{counts: map[string]int{}, fail: true}
	l := newPGLimiter(db, "login", 2, time.Minute, newRateLimiter(2, time.Minute), nil)
	if !l.Allow(ctx, "x") || !l.Allow(ctx, "x") || l.Allow(ctx, "x") {
		t.Fatal("без базы лимит должен работать в памяти процесса, а не отключаться")
	}
	off := newPGLimiter(db, "chat", 0, time.Minute, newRateLimiter(0, time.Minute), nil)
	for i := 0; i < 5; i++ {
		if !off.Allow(ctx, "x") {
			t.Fatal("limit=0 — без ограничений")
		}
	}
}
