package service

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
	"github.com/pulse/career-assistant/internal/semantic"
)

// SetSemantic подключает семантический поиск (nil — выключен, работает поиск по словам).
func (s *Service) SetSemantic(e *semantic.Engine) { s.sem = e }

// ---------- Поиск по каталогу ----------

type SearchInput struct {
	Query  string
	Kinds  []string
	Format string
	Limit  int
}

type SearchResult struct {
	Query    string            `json:"query"`
	Mode     string            `json:"mode"` // semantic | keyword
	Model    string            `json:"model,omitempty"`
	Results  []semantic.Result `json:"results"`
	Warnings []string          `json:"warnings"`
}

var validKinds = map[string]bool{semantic.KindRole: true, semantic.KindCourse: true, semantic.KindEvent: true,
	semantic.KindVacancy: true, semantic.KindSkill: true}

// SearchCatalog — поиск по смыслу свободного текста: «хочу придумывать интерфейсы»
// находит роль UX/UI-дизайнера, курсы по Figma и встречи с дизайнерами.
func (s *Service) SearchCatalog(ctx context.Context, in SearchInput) (*SearchResult, error) {
	in.Query = strings.TrimSpace(in.Query)
	if in.Query == "" || len([]rune(in.Query)) > 500 {
		return nil, fmt.Errorf("%w: запрос q должен быть от 1 до 500 символов", domain.ErrValidation)
	}
	for _, k := range in.Kinds {
		if !validKinds[k] {
			return nil, fmt.Errorf("%w: неизвестный вид %q (role, course, event, vacancy, skill)", domain.ErrValidation, k)
		}
	}
	if in.Limit <= 0 || in.Limit > 50 {
		in.Limit = 10
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	opt := semantic.SearchOptions{Kinds: in.Kinds, Limit: in.Limit, Format: in.Format}
	res := &SearchResult{Query: in.Query, Warnings: []string{}}
	if s.sem != nil {
		hits, err := s.sem.Search(ctx, cat, in.Query, opt)
		if err == nil {
			if hits == nil {
				hits = []semantic.Result{}
			}
			res.Mode, res.Model, res.Results = "semantic", s.sem.Model(), hits
			if len(hits) == 0 && s.sem.Status().Syncing {
				res.Warnings = append(res.Warnings, "Индекс каталога ещё строится — повторите запрос через минуту.")
			}
			return res, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		s.log.Warn("semantic search failed, falling back to keywords", "err", err)
		res.Warnings = append(res.Warnings, "Семантический поиск временно недоступен — показаны результаты поиска по словам.")
	}
	res.Mode, res.Results = "keyword", semantic.LexicalSearch(cat, in.Query, opt)
	if res.Results == nil {
		res.Results = []semantic.Result{}
	}
	return res, nil
}

// SimilarItems — похожие элементы каталога: курсы к роли, похожие вакансии и т. п.
func (s *Service) SimilarItems(ctx context.Context, kind, id string, kinds []string, limit int) (*SearchResult, error) {
	if !validKinds[kind] {
		return nil, fmt.Errorf("%w: неизвестный вид %q", domain.ErrValidation, kind)
	}
	for _, k := range kinds {
		if !validKinds[k] {
			return nil, fmt.Errorf("%w: неизвестный вид %q", domain.ErrValidation, k)
		}
	}
	if s.sem == nil {
		return nil, fmt.Errorf("%w: семантический поиск выключен или не настроен (см. EMBEDDINGS_PROVIDER и журнал запуска)", domain.ErrConflict)
	}
	if limit <= 0 || limit > 30 {
		limit = 5
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	hits, err := s.sem.Similar(ctx, cat, semantic.Key{Kind: kind, ID: id}, semantic.SearchOptions{Kinds: kinds, Limit: limit})
	if err != nil {
		return nil, err
	}
	if hits == nil {
		hits = []semantic.Result{}
	}
	return &SearchResult{Mode: "semantic", Model: s.sem.Model(), Results: hits, Warnings: []string{}}, nil
}

func (s *Service) SemanticStatus() semantic.Status {
	if s.sem == nil {
		return semantic.Status{Enabled: false, Indexed: map[string]int{}}
	}
	return s.sem.Status()
}

// Reindex — полный пересчёт эмбеддингов (например, после смены модели или правки текстов документов).
func (s *Service) Reindex(ctx context.Context, force bool) (*semantic.SyncReport, error) {
	if s.sem == nil {
		return nil, fmt.Errorf("%w: семантический поиск выключен или не настроен (см. EMBEDDINGS_PROVIDER и журнал запуска)", domain.ErrConflict)
	}
	cat, err := s.ReloadCatalog(ctx)
	if err != nil {
		return nil, err
	}
	return s.sem.Sync(ctx, cat, force)
}

// ---------- Семантика в подборе ролей и диалоге ----------

// semanticTimeout — эмбеддинги не должны задерживать ответ студенту: при сбое работаем без них.
const semanticTimeout = 4 * time.Second

// roleAffinity — близость рассказанного студентом к ролям каталога (0..1) или nil.
func (s *Service) roleAffinity(ctx context.Context, cat *matching.Catalog, p *domain.StudentProfile, extra string) map[string]float64 {
	if s.sem == nil {
		return nil
	}
	text := studentText(p, extra)
	if text == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, semanticTimeout)
	defer cancel()
	aff, err := s.sem.RoleAffinity(ctx, cat, text)
	if err != nil {
		s.log.Warn("role affinity failed", "err", err)
		return nil
	}
	return semantic.Rescale(aff, 0.02)
}

// studentText — то, что студент рассказал о себе своими словами (без отрицаний).
func studentText(p *domain.StudentProfile, extra string) string {
	var parts []string
	add := func(xs ...string) {
		for _, x := range xs {
			if x = strings.TrimSpace(x); x != "" {
				parts = append(parts, x)
			}
		}
	}
	add(p.Specialty, p.About, p.Goals)
	if len(p.Interests) > 0 {
		add("Интересы: " + strings.Join(p.Interests, ", "))
	}
	add(p.Experience...)
	add(positiveText(extra))
	return strings.Join(parts, ". ")
}

// positiveText убирает из реплики части с отрицанием: «продажи не люблю» не должно
// приближать студента к продажам — эмбеддинги отрицание не различают.
func positiveText(text string) string {
	var keep []string
	for _, clause := range reClause.Split(strings.ToLower(strings.ReplaceAll(text, "ё", "е")), -1) {
		clause = strings.TrimSpace(clause)
		if clause != "" && !isNegative(clause) {
			keep = append(keep, clause)
		}
	}
	return strings.Join(keep, ". ")
}

// CatalogHit — элемент каталога, найденный по смыслу реплики (для подсказок в интерфейсе).
type CatalogHit struct {
	Kind   string   `json:"kind"`
	ID     string   `json:"id"`
	Title  string   `json:"title"`
	Score  float64  `json:"score"`
	Topics []string `json:"topics"`
}

// relevantCatalog — RAG для диалога: роли, курсы, мероприятия и стажировки, близкие к реплике.
func (s *Service) relevantCatalog(ctx context.Context, cat *matching.Catalog, text string) []semantic.Result {
	if s.sem == nil {
		return nil
	}
	q := stripRequestWords(positiveText(text))
	if len([]rune(q)) < 8 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, semanticTimeout)
	defer cancel()
	opt := semantic.SearchOptions{Limit: 5}
	if k := requestedKind(text); k != "" { // прямой вопрос о курсах/мероприятиях/стажировках
		opt.Kinds, opt.Limit = []string{k}, 4
	}
	hits, err := s.sem.Search(ctx, cat, q, opt)
	if err != nil {
		s.log.Warn("catalog retrieval failed", "err", err)
		return nil
	}
	// для диалога важна точность: оставляем то, что заметно выше порога или совпало по темам/навыкам
	var out []semantic.Result
	for _, h := range hits {
		if len(h.MatchedTopics) > 0 || len(h.MatchedSkills) > 0 || h.Lexical > 0 {
			out = append(out, h)
		}
	}
	return out
}

// requestWords — слова-просьбы («какие курсы есть…»): они говорят, что искать, а не о чём,
// и в поиске по смыслу только мешают (вид элемента выбирает catalogAnswer).
var requestWords = map[string]bool{"какие": true, "какой": true, "какая": true, "посоветуй": true, "подскажи": true, "найди": true,
	"покажи": true, "курс": true, "курсы": true, "курсов": true, "мероприятие": true, "мероприятия": true, "мероприятий": true,
	"стажировка": true, "стажировки": true, "стажировку": true, "вакансия": true, "вакансии": true, "вакансий": true, "есть": true}

func stripRequestWords(text string) string {
	var keep []string
	for _, w := range strings.Fields(matching.NormalizeText(text)) {
		if !requestWords[w] {
			keep = append(keep, w)
		}
	}
	return strings.Join(keep, " ")
}

func toCatalogHits(rs []semantic.Result) []CatalogHit {
	out := make([]CatalogHit, 0, len(rs))
	for _, r := range rs {
		out = append(out, CatalogHit{Kind: r.Kind, ID: r.ID, Title: r.Title, Score: r.Score, Topics: r.MatchedTopics})
	}
	return out
}

var kindNames = map[string]string{
	semantic.KindRole: "роль", semantic.KindCourse: "курс", semantic.KindEvent: "мероприятие",
	semantic.KindVacancy: "вакансия", semantic.KindSkill: "навык",
}

// retrievedBlock — найденное по смыслу реплики для системного промпта.
func retrievedBlock(rs []semantic.Result) string {
	if len(rs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("НАЙДЕНО В КАТАЛОГЕ ПО СМЫСЛУ ПОСЛЕДНЕЙ РЕПЛИКИ (упоминай, только если это уместно в разговоре; других курсов, мероприятий и вакансий не придумывай):\n")
	for _, r := range rs {
		fmt.Fprintf(&b, "- %s «%s»", kindNames[r.Kind], r.Title)
		switch it := r.Item.(type) {
		case *domain.Course:
			fmt.Fprintf(&b, ", %s, %d ч", it.Provider, it.DurationHours)
		case *domain.Event:
			fmt.Fprintf(&b, ", %s, ведёт %s (%s)", it.StartsAt.Format("02.01.2006"), it.ExpertName, it.ExpertPosition)
		case *domain.Vacancy:
			fmt.Fprintf(&b, ", %s, %s", it.Company, it.City)
		}
		if len(r.MatchedTopics) > 0 {
			fmt.Fprintf(&b, " — темы: %s", strings.Join(r.MatchedTopics, ", "))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// catalogAnswer — ответ без LLM на прямой вопрос о курсах, мероприятиях или стажировках.
// requestedKind — о каком виде элементов каталога прямо спрашивает студент.
// reStudyYear — «на 2 курсе», «третьего курса»: это год обучения, а не просьба подобрать курсы.
var reStudyYear = regexp.MustCompile(`(\d\s*-?(й|ом|м|го)?|перв\S*|втор\S*|трет\S*|четв[её]рт\S*|пят\S*|шест\S*|выпускн\S*|старш\S*|младш\S*)\s+курс\S*|курсе`)

func requestedKind(text string) string {
	t := reStudyYear.ReplaceAllString(strings.ToLower(text), " ")
	switch {
	case containsAny(t, []string{"курс", "поучиться", "где учиться", "чему учиться", "обучени"}):
		return semantic.KindCourse
	case containsAny(t, []string{"мероприят", "встреч", "эксперт", "мастер-класс", "митап", "вебинар"}):
		return semantic.KindEvent
	case containsAny(t, []string{"стажир", "ваканс", "работу найти", "устроиться"}):
		return semantic.KindVacancy
	}
	return ""
}

func catalogAnswer(text string, rs []semantic.Result) string {
	want := requestedKind(text)
	if want == "" {
		return ""
	}
	var lines []string
	for _, r := range rs {
		if r.Kind != want {
			continue
		}
		line := "• «" + r.Title + "»"
		switch it := r.Item.(type) {
		case *domain.Course:
			line += fmt.Sprintf(" — %s, %d ч, формат: %s", it.Provider, it.DurationHours, it.Format)
		case *domain.Event:
			line += fmt.Sprintf(" — %s, %s (%s)", it.StartsAt.Format("02.01"), it.ExpertName, it.ExpertPosition)
		case *domain.Vacancy:
			line += fmt.Sprintf(" — %s, %s", it.Company, it.City)
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	intro := map[string]string{
		semantic.KindCourse:  "Вот что есть на платформе по этой теме:",
		semantic.KindEvent:   "Ближайшие встречи по этой теме:",
		semantic.KindVacancy: "Из актуальных стажировок и вакансий подходят:",
	}[want]
	return intro + "\n" + strings.Join(lines, "\n") + "\n\nЧто из этого откликается больше? Могу встроить это в твою траекторию."
}

// suggestSkills — для нераспознанных названий навыков из внешних систем подбирает
// близкие по смыслу навыки справочника (best effort, без ошибок наружу).
func (s *Service) suggestSkills(ctx context.Context, names []string) map[string][]semantic.SkillSuggestion {
	if s.sem == nil || len(names) == 0 {
		return nil
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*semanticTimeout)
	defer cancel()
	out, err := s.sem.SuggestSkills(ctx, cat, names, s.cfg.Embeddings.MinScore+0.2)
	if err != nil {
		s.log.Warn("skill suggestions failed", "err", err)
		return nil
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
