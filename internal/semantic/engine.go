package semantic

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

// Engine — индексатор и поиск по каталогу. Индексация инкрементальная: эмбеддинги
// пересчитываются только для элементов, текст которых изменился (по хэшу содержимого).
type Engine struct {
	emb      Embedder
	store    VectorStore
	log      *slog.Logger
	minScore float64

	pending atomic.Pointer[matching.Catalog]
	running atomic.Bool
	syncMu  sync.Mutex

	stMu   sync.RWMutex
	status Status

	docsCache atomic.Pointer[docSet]

	qcMu   sync.Mutex
	qcache map[string][]float32
}

type Status struct {
	Enabled      bool           `json:"enabled"`
	Backend      string         `json:"backend"`
	Model        string         `json:"model"`
	Dim          int            `json:"dim"`
	MinScore     float64        `json:"min_score"`
	Indexed      map[string]int `json:"indexed"`
	Syncing      bool           `json:"syncing"`
	LastSync     *time.Time     `json:"last_sync,omitempty"`
	LastDuration string         `json:"last_duration,omitempty"`
	LastEmbedded int            `json:"last_embedded"`
	LastDeleted  int            `json:"last_deleted"`
	LastError    string         `json:"last_error,omitempty"`
}

func NewEngine(emb Embedder, store VectorStore, minScore float64, log *slog.Logger) *Engine {
	e := &Engine{emb: emb, store: store, log: log, minScore: minScore, qcache: map[string][]float32{}}
	e.status = Status{Enabled: true, Backend: store.Backend(), Model: emb.Model(), MinScore: minScore, Indexed: map[string]int{}}
	return e
}

func (e *Engine) Model() string { return e.emb.Model() }

func (e *Engine) Status() Status {
	e.stMu.RLock()
	defer e.stMu.RUnlock()
	st := e.status
	st.Indexed = map[string]int{}
	for k, v := range e.status.Indexed {
		st.Indexed[k] = v
	}
	st.Syncing = e.running.Load()
	return st
}

// ---------- Документы каталога ----------

type Doc struct {
	Key
	Title    string
	Text     string
	Skills   []string
	stems    map[string]bool
	concepts map[string]bool
}

type docSet struct {
	cat  *matching.Catalog
	docs map[Key]*Doc
	list []*Doc
}

func (e *Engine) docs(cat *matching.Catalog) *docSet {
	if ds := e.docsCache.Load(); ds != nil && ds.cat == cat {
		return ds
	}
	list := Documents(cat)
	ds := &docSet{cat: cat, docs: make(map[Key]*Doc, len(list)), list: list}
	for _, d := range list {
		ds.docs[d.Key] = d
	}
	e.docsCache.Store(ds)
	return ds
}

// Documents строит тексты для индексации: название важнее, поэтому повторяется.
func Documents(cat *matching.Catalog) []*Doc {
	var out []*Doc
	names := func(ids []string) string {
		var xs []string
		for _, id := range ids {
			xs = append(xs, cat.SkillName(id))
		}
		return strings.Join(xs, ", ")
	}
	reqIDs := func(rs []domain.RequiredSkill) []string {
		var xs []string
		for _, r := range rs {
			xs = append(xs, r.Skill)
		}
		return xs
	}
	add := func(kind, id, title string, skills []string, parts ...string) {
		text := strings.Join(append([]string{title, title}, parts...), ". ")
		d := &Doc{Key: Key{kind, id}, Title: title, Text: text, Skills: skills}
		d.stems = stemSet(text)
		d.concepts = toSet(Concepts(Tokens(text)))
		out = append(out, d)
	}
	for _, r := range cat.Roles {
		sk := reqIDs(r.Skills)
		add(KindRole, r.ID, r.Title, sk, r.Area, r.Description, r.DayInLife, "Интересы: "+strings.Join(r.Tags, ", "),
			"Навыки: "+names(sk), "Ценности: "+strings.Join(r.Values, ", "), r.EntryLevel)
	}
	for _, c := range cat.Courses {
		var sk []string
		for _, s := range c.Skills {
			sk = append(sk, s.Skill)
		}
		add(KindCourse, c.ID, c.Title, sk, c.Description, c.Provider, "Навыки: "+names(sk))
	}
	for _, ev := range cat.Events {
		var roles []string
		for _, id := range ev.RoleIDs {
			if r := cat.Role(id); r != nil {
				roles = append(roles, r.Title)
			}
		}
		add(KindEvent, ev.ID, ev.Title, ev.Skills, ev.Kind, ev.Description, ev.ExpertPosition,
			"Навыки: "+names(ev.Skills), "Для ролей: "+strings.Join(roles, ", "))
	}
	for _, v := range cat.Vacancies {
		role := ""
		if r := cat.Role(v.RoleID); r != nil {
			role = r.Title
		}
		sk := reqIDs(v.Skills)
		add(KindVacancy, v.ID, v.Title, sk, v.Company, v.Description, role, "Навыки: "+names(sk))
	}
	ids := make([]string, 0, len(cat.Skills))
	for id := range cat.Skills {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		s := cat.Skills[id]
		cat := "профессиональный навык"
		if s.Category == domain.SkillSoft {
			cat = "мягкий навык"
		}
		add(KindSkill, s.ID, s.Name, []string{s.ID}, strings.Join(s.Aliases, ", "), cat)
	}
	return out
}

func hashText(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:16])
}

// ---------- Индексация ----------

type SyncReport struct {
	Embedded int `json:"embedded"`
	Deleted  int `json:"deleted"`
	Total    int `json:"total"`
	Pruned   int `json:"pruned_other_models,omitempty"`
}

// TriggerSync запускает фоновую синхронизацию; частые вызовы схлопываются в одну.
func (e *Engine) TriggerSync(cat *matching.Catalog) {
	e.pending.Store(cat)
	if !e.running.CompareAndSwap(false, true) {
		return
	}
	go func() {
		for {
			c := e.pending.Swap(nil)
			if c == nil {
				e.running.Store(false)
				// снимок мог прийти между Swap и Store — подхватываем его
				if e.pending.Load() != nil && e.running.CompareAndSwap(false, true) {
					continue
				}
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
			if _, err := e.Sync(ctx, c, false); err != nil {
				e.log.Warn("semantic index sync failed", "err", err)
			}
			cancel()
		}
	}()
}

// Sync приводит индекс в соответствие с каталогом. force — пересчитать все эмбеддинги.
func (e *Engine) Sync(ctx context.Context, cat *matching.Catalog, force bool) (*SyncReport, error) {
	e.syncMu.Lock()
	defer e.syncMu.Unlock()
	start := time.Now()
	rep, err := e.sync(ctx, cat, force)
	if err == nil && force {
		// полный пересчёт — заодно убираем векторы прежних моделей
		if n, perr := e.store.Prune(ctx, e.emb.Model()); perr == nil {
			rep.Pruned = n
		}
	}
	e.stMu.Lock()
	now := time.Now()
	e.status.LastSync = &now
	e.status.LastDuration = time.Since(start).Round(time.Millisecond).String()
	if err != nil {
		e.status.LastError = err.Error()
	} else {
		e.status.LastError = ""
		e.status.LastEmbedded, e.status.LastDeleted = rep.Embedded, rep.Deleted
	}
	e.stMu.Unlock()
	if err == nil {
		e.log.Info("semantic index synced", "model", e.emb.Model(), "backend", e.store.Backend(),
			"embedded", rep.Embedded, "deleted", rep.Deleted, "total", rep.Total, "took", time.Since(start).Round(time.Millisecond).String())
	}
	return rep, err
}

func (e *Engine) sync(ctx context.Context, cat *matching.Catalog, force bool) (*SyncReport, error) {
	model := e.emb.Model()
	existing, err := e.store.Hashes(ctx, model)
	if err != nil {
		return nil, fmt.Errorf("чтение индекса: %w", err)
	}
	docs := e.docs(cat).list
	rep := &SyncReport{Total: len(docs)}
	var todo []*Doc
	seen := make(map[Key]bool, len(docs))
	counts := map[string]int{}
	for _, d := range docs {
		seen[d.Key] = true
		counts[d.Kind]++
		if force || existing[d.Key] != hashText(d.Text) {
			todo = append(todo, d)
		}
	}
	bs := e.emb.BatchSize()
	for i := 0; i < len(todo); i += bs {
		batch := todo[i:min(i+bs, len(todo))]
		texts := make([]string, len(batch))
		for j, d := range batch {
			texts[j] = d.Text
		}
		vecs, err := e.emb.Embed(ctx, texts, Document)
		if err != nil {
			return rep, fmt.Errorf("эмбеддинги: %w", err)
		}
		items := make([]Item, len(batch))
		for j, d := range batch {
			items[j] = Item{Key: d.Key, Hash: hashText(d.Text), Vector: vecs[j]}
		}
		if err := e.store.Upsert(ctx, model, items); err != nil {
			return rep, fmt.Errorf("запись индекса: %w", err)
		}
		rep.Embedded += len(batch)
		e.setDim(len(vecs[0]))
	}
	var stale []Key
	for k := range existing {
		if !seen[k] {
			stale = append(stale, k)
		}
	}
	if len(stale) > 0 {
		if err := e.store.Delete(ctx, model, stale); err != nil {
			return rep, fmt.Errorf("очистка индекса: %w", err)
		}
		rep.Deleted = len(stale)
	}
	e.stMu.Lock()
	e.status.Indexed = counts
	e.stMu.Unlock()
	return rep, nil
}

func (e *Engine) setDim(d int) {
	e.stMu.Lock()
	e.status.Dim = d
	e.stMu.Unlock()
}

// ---------- Эмбеддинги запросов (с кэшем) ----------

func (e *Engine) EmbedQueries(ctx context.Context, texts ...string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	var missIdx []int
	var miss []string
	e.qcMu.Lock()
	for i, t := range texts {
		if v, ok := e.qcache[t]; ok {
			out[i] = v
		} else {
			missIdx = append(missIdx, i)
			miss = append(miss, t)
		}
	}
	e.qcMu.Unlock()
	if len(miss) == 0 {
		return out, nil
	}
	vecs, err := e.emb.Embed(ctx, miss, Query)
	if err != nil {
		return nil, err
	}
	e.qcMu.Lock()
	if len(e.qcache) > 2000 {
		e.qcache = map[string][]float32{}
	}
	for j, i := range missIdx {
		out[i] = vecs[j]
		e.qcache[texts[i]] = vecs[j]
	}
	e.qcMu.Unlock()
	if len(vecs) > 0 {
		e.setDim(len(vecs[0]))
	}
	return out, nil
}

// ---------- Поиск ----------

type SearchOptions struct {
	Kinds  []string
	Limit  int
	Format string // online | offline | hybrid — для курсов, мероприятий и вакансий
	// MinScore — порог косинусного сходства; 0 — порог движка по умолчанию.
	MinScore float64
}

type Result struct {
	Kind          string   `json:"kind"`
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Score         float64  `json:"score"`    // итоговый гибридный балл
	Semantic      float64  `json:"semantic"` // косинусное сходство эмбеддингов
	Lexical       float64  `json:"lexical"`  // совпадение слов и навыков
	MatchedSkills []string `json:"matched_skills"`
	MatchedTopics []string `json:"matched_topics"`
	Item          any      `json:"item"`
}

const (
	wSemantic = 0.75
	wLexical  = 0.25
)

// Search — гибридный поиск: кандидаты из векторного индекса переранжируются
// с учётом совпадения слов и навыков, результат объясним (какие навыки и темы совпали).
func (e *Engine) Search(ctx context.Context, cat *matching.Catalog, query string, opt SearchOptions) ([]Result, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if opt.Limit <= 0 {
		opt.Limit = 10
	}
	if len(opt.Kinds) == 0 {
		opt.Kinds = []string{KindRole, KindCourse, KindEvent, KindVacancy}
	}
	vecs, err := e.EmbedQueries(ctx, query)
	if err != nil {
		return nil, err
	}
	pool := max(opt.Limit*4, 40)
	hits, err := e.store.Search(ctx, e.emb.Model(), vecs[0], opt.Kinds, pool)
	if err != nil {
		return nil, err
	}
	return e.rerank(cat, query, hits, opt, nil), nil
}

// Similar — элементы каталога, похожие на заданный (например, курсы к роли или похожие вакансии).
func (e *Engine) Similar(ctx context.Context, cat *matching.Catalog, key Key, opt SearchOptions) ([]Result, error) {
	ds := e.docs(cat)
	d, ok := ds.docs[key]
	if !ok {
		return nil, domain.ErrNotFound
	}
	if opt.Limit <= 0 {
		opt.Limit = 5
	}
	if len(opt.Kinds) == 0 {
		opt.Kinds = []string{key.Kind}
	}
	vec, err := e.store.Get(ctx, e.emb.Model(), key)
	if err != nil {
		return nil, err
	}
	if vec == nil { // ещё не проиндексирован — считаем на лету
		vs, err := e.emb.Embed(ctx, []string{d.Text}, Document)
		if err != nil {
			return nil, err
		}
		vec = vs[0]
	}
	hits, err := e.store.Search(ctx, e.emb.Model(), vec, opt.Kinds, max(opt.Limit*4, 40))
	if err != nil {
		return nil, err
	}
	return e.rerank(cat, d.Text, hits, opt, &key), nil
}

func (e *Engine) rerank(cat *matching.Catalog, query string, hits []Hit, opt SearchOptions, exclude *Key) []Result {
	ds := e.docs(cat)
	minScore := opt.MinScore
	if minScore <= 0 {
		minScore = e.minScore
	}
	q := newLexQuery(cat, query)
	var out []Result
	for _, h := range hits {
		if exclude != nil && h.Key == *exclude {
			continue
		}
		d, ok := ds.docs[h.Key]
		if !ok || h.Score < minScore { // элемент снят с публикации или слишком далёк по смыслу
			continue
		}
		item := lookup(cat, h.Key)
		if item == nil || !formatOK(item, opt.Format) {
			continue
		}
		r := Result{Kind: h.Kind, ID: h.ID, Title: d.Title, Semantic: round3(h.Score), Item: item}
		lex := q.score(cat, d, &r)
		r.Lexical = round3(lex)
		r.Score = round3(wSemantic*h.Score + wLexical*lex)
		out = append(out, r)
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Score > out[b].Score })
	if len(out) > opt.Limit {
		out = out[:opt.Limit]
	}
	return out
}

// RoleAffinity — косинусная близость текста (о студенте) к каждой роли каталога.
func (e *Engine) RoleAffinity(ctx context.Context, cat *matching.Catalog, text string) (map[string]float64, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	vecs, err := e.EmbedQueries(ctx, text)
	if err != nil {
		return nil, err
	}
	hits, err := e.store.Search(ctx, e.emb.Model(), vecs[0], []string{KindRole}, len(cat.Roles)+10)
	if err != nil {
		return nil, err
	}
	out := make(map[string]float64, len(hits))
	for _, h := range hits {
		if cat.Role(h.ID) != nil {
			out[h.ID] = h.Score
		}
	}
	return out, nil
}

// Rescale переводит сырые косинусы ролей в 0..1 относительно медианы: роли не ближе медианы
// получают 0, самая близкая — 1. Если разброс слишком мал, текст ничего не говорит о ролях — nil.
func Rescale(aff map[string]float64, minSpread float64) map[string]float64 {
	if len(aff) < 3 {
		return nil
	}
	vals := make([]float64, 0, len(aff))
	for _, v := range aff {
		vals = append(vals, v)
	}
	sort.Float64s(vals)
	med, top := vals[len(vals)/2], vals[len(vals)-1]
	if top-med < minSpread {
		return nil
	}
	out := make(map[string]float64, len(aff))
	for k, v := range aff {
		out[k] = math.Max(0, math.Min(1, (v-med)/(top-med)))
	}
	return out
}

// SkillSuggestion — ближайший навык справочника для нераспознанного названия.
type SkillSuggestion struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	Score float64 `json:"score"`
}

// SuggestSkills подбирает навыки справочника, близкие по смыслу к неизвестным названиям из внешних систем.
func (e *Engine) SuggestSkills(ctx context.Context, cat *matching.Catalog, names []string, minScore float64) (map[string][]SkillSuggestion, error) {
	if len(names) == 0 {
		return nil, nil
	}
	vecs, err := e.EmbedQueries(ctx, names...)
	if err != nil {
		return nil, err
	}
	out := map[string][]SkillSuggestion{}
	for i, n := range names {
		hits, err := e.store.Search(ctx, e.emb.Model(), vecs[i], []string{KindSkill}, 3)
		if err != nil {
			return nil, err
		}
		for _, h := range hits {
			if h.Score < minScore {
				continue
			}
			if s, ok := cat.Skills[h.ID]; ok {
				out[n] = append(out[n], SkillSuggestion{ID: s.ID, Name: s.Name, Score: round3(h.Score)})
			}
		}
	}
	return out, nil
}

func lookup(cat *matching.Catalog, k Key) any {
	switch k.Kind {
	case KindRole:
		if r := cat.Role(k.ID); r != nil {
			return r
		}
	case KindCourse:
		if c := cat.Course(k.ID); c != nil {
			return c
		}
	case KindEvent:
		if ev := cat.Event(k.ID); ev != nil {
			return ev
		}
	case KindVacancy:
		if v := cat.Vacancy(k.ID); v != nil {
			return v
		}
	case KindSkill:
		if s, ok := cat.Skills[k.ID]; ok {
			return s
		}
	}
	return nil
}

func formatOK(item any, format string) bool {
	if format == "" || format == "any" {
		return true
	}
	var f string
	switch v := item.(type) {
	case *domain.Course:
		f = v.Format
	case *domain.Event:
		f = v.Format
	case *domain.Vacancy:
		f = v.Format
	default:
		return true
	}
	if f == "" || f == "hybrid" || f == format {
		return true
	}
	// «remote» у вакансий равнозначен «online»
	return (format == "online" && f == "remote") || (format == "remote" && f == "online")
}

func stemSet(text string) map[string]bool {
	m := map[string]bool{}
	for _, w := range Tokens(text) {
		m[Stem(w)] = true
	}
	return m
}

func toSet(xs []string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

func round3(f float64) float64 { return math.Round(f*1000) / 1000 }

var conceptLabels = map[string]string{
	"data": "данные и аналитика", "ml": "машинное обучение и ИИ", "code": "программирование", "web": "веб-разработка",
	"design": "дизайн", "creative": "творчество", "texts": "тексты", "media": "медиа и соцсети", "marketing": "маркетинг",
	"business": "бизнес и продажи", "people": "общение с людьми", "hr": "работа с персоналом", "care": "помощь людям",
	"teaching": "обучение других", "management": "управление и организация", "product": "продукт и пользователи",
	"research": "исследования", "math": "математика", "security": "безопасность", "games": "игры",
	"finance": "финансы", "quality": "качество и тестирование", "engineering": "инженерия", "requirements": "требования и процессы",
}

func ConceptLabel(c string) string {
	if l, ok := conceptLabels[c]; ok {
		return l
	}
	return c
}
