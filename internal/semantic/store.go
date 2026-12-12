package semantic

import (
	"context"
	"math"
	"sort"
	"sync"
)

// Kinds — виды элементов каталога, которые индексируются.
const (
	KindRole    = "role"
	KindCourse  = "course"
	KindEvent   = "event"
	KindVacancy = "vacancy"
	KindSkill   = "skill"
)

var AllKinds = []string{KindRole, KindCourse, KindEvent, KindVacancy, KindSkill}

type Key struct {
	Kind string
	ID   string
}

type Item struct {
	Key
	Hash   string
	Vector []float32
}

type Hit struct {
	Key
	Score float64 // косинусное сходство
}

// VectorStore хранит векторы элементов каталога. Векторы разных моделей изолированы.
type VectorStore interface {
	Backend() string
	Hashes(ctx context.Context, model string) (map[Key]string, error)
	Upsert(ctx context.Context, model string, items []Item) error
	Delete(ctx context.Context, model string, keys []Key) error
	Search(ctx context.Context, model string, vec []float32, kinds []string, limit int) ([]Hit, error)
	Get(ctx context.Context, model string, key Key) ([]float32, error)
	// Prune удаляет векторы всех моделей, кроме указанной (после смены модели эмбеддингов).
	Prune(ctx context.Context, keepModel string) (int, error)
}

// Memory — векторное хранилище в памяти процесса: используется, если в PostgreSQL нет pgvector.
// Для каталога платформы (сотни–тысячи элементов) точный перебор занимает доли миллисекунды.
type Memory struct {
	mu   sync.RWMutex
	data map[string]map[Key]Item
}

func NewMemory() *Memory { return &Memory{data: map[string]map[Key]Item{}} }

func (m *Memory) Backend() string { return "memory" }

func (m *Memory) Hashes(_ context.Context, model string) (map[Key]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[Key]string{}
	for k, it := range m.data[model] {
		out[k] = it.Hash
	}
	return out, nil
}

func (m *Memory) Upsert(_ context.Context, model string, items []Item) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data[model] == nil {
		m.data[model] = map[Key]Item{}
	}
	for _, it := range items {
		m.data[model][it.Key] = it
	}
	return nil
}

func (m *Memory) Delete(_ context.Context, model string, keys []Key) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		delete(m.data[model], k)
	}
	return nil
}

func (m *Memory) Search(_ context.Context, model string, vec []float32, kinds []string, limit int) ([]Hit, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	allowed := map[string]bool{}
	for _, k := range kinds {
		allowed[k] = true
	}
	var hits []Hit
	for k, it := range m.data[model] {
		if len(allowed) > 0 && !allowed[k.Kind] {
			continue
		}
		if len(it.Vector) != len(vec) {
			continue
		}
		hits = append(hits, Hit{Key: k, Score: Cosine(vec, it.Vector)})
	}
	sort.Slice(hits, func(a, b int) bool {
		if hits[a].Score != hits[b].Score {
			return hits[a].Score > hits[b].Score
		}
		return hits[a].ID < hits[b].ID
	})
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

func (m *Memory) Prune(_ context.Context, keepModel string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for model, items := range m.data {
		if model != keepModel {
			n += len(items)
			delete(m.data, model)
		}
	}
	return n, nil
}

func (m *Memory) Get(_ context.Context, model string, key Key) ([]float32, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	it, ok := m.data[model][key]
	if !ok {
		return nil, nil
	}
	return it.Vector, nil
}

// Normalize приводит вектор к единичной длине (косинус = скалярное произведение).
func Normalize(v []float32) []float32 {
	var s float64
	for _, x := range v {
		s += float64(x) * float64(x)
	}
	if s == 0 {
		return v
	}
	n := float32(1 / math.Sqrt(s))
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = x * n
	}
	return out
}

func Cosine(a, b []float32) float64 {
	if len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}
