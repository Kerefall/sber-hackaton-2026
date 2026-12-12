package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/llm"
	"github.com/pulse/career-assistant/internal/skillcheck"
	"github.com/pulse/career-assistant/internal/storage"
)

// SkillQuestionInput — задача навыка от методиста.
type SkillQuestionInput struct {
	Skill   string   `json:"skill"`
	Tier    int      `json:"tier"`
	Topic   string   `json:"topic"`
	Text    string   `json:"text"`
	Options []string `json:"options"`
	Answer  int      `json:"answer"`
	Explain string   `json:"explain"`
}

// SkillQuestionView — задача с результатом автоматической проверки.
type SkillQuestionView struct {
	storage.SkillQuestion
	SkillName string            `json:"skill_name"`
	Check     skillcheck.Report `json:"check"`
}

type SkillQuestionList struct {
	Items    []SkillQuestionView `json:"items"`
	Coverage map[int]int         `json:"coverage,omitempty"` // задач в выдаче по уровням (при фильтре по навыку)
}

func bankID(id string) string { return "m-" + id }

func toBank(q storage.SkillQuestion) skillcheck.Question {
	return skillcheck.Question{ID: bankID(q.ID), Skill: q.Skill, Tier: q.Tier, Topic: strings.TrimSpace(q.Topic), Text: strings.TrimSpace(q.Text),
		Options: q.Options, Answer: q.Answer, Explain: strings.TrimSpace(q.Explain)}
}

// reloadSkillBank подключает одобренные задачи к банку. Вызывается при обновлении каталога
// (раз в 5 минут на каждом экземпляре) и сразу после решения методиста.
func (s *Service) reloadSkillBank(ctx context.Context) error {
	approved, err := s.store.ListSkillQuestions(ctx, "approved", "", 10000)
	if err != nil {
		return err
	}
	retired, err := s.store.ListSkillQuestions(ctx, "retired", "", 10000)
	if err != nil {
		return err
	}
	conv := func(in []storage.SkillQuestion) []skillcheck.Question {
		out := make([]skillcheck.Question, 0, len(in))
		for _, q := range in {
			out = append(out, toBank(q))
		}
		return out
	}
	skillcheck.SetExtra(conv(approved), conv(retired))
	return nil
}

// existingFor — задачи навыка, с которыми сравнивается новая: встроенные и уже одобренные.
func (s *Service) existingFor(ctx context.Context, skill string) ([]skillcheck.Question, error) {
	out := skillcheck.Builtin(skill)
	approved, err := s.store.ListSkillQuestions(ctx, "approved", skill, 10000)
	if err != nil {
		return nil, err
	}
	for _, q := range approved {
		out = append(out, toBank(q))
	}
	return out, nil
}

func (s *Service) sqView(ctx context.Context, q *storage.SkillQuestion, existing []skillcheck.Question) (SkillQuestionView, error) {
	var err error
	if existing == nil {
		if existing, err = s.existingFor(ctx, q.Skill); err != nil {
			return SkillQuestionView{}, err
		}
	}
	name := q.Skill
	if cat, err := s.Catalog(ctx); err == nil {
		name = cat.SkillName(q.Skill)
	}
	return SkillQuestionView{SkillQuestion: *q, SkillName: name, Check: skillcheck.Validate(toBank(*q), existing)}, nil
}

// checkInput — жёсткие ограничения (неизвестный навык, огромный текст); остальное — в отчёте проверки.
func (s *Service) checkInput(ctx context.Context, in *SkillQuestionInput) error {
	cat, err := s.Catalog(ctx)
	if err != nil {
		return err
	}
	in.Skill = strings.TrimSpace(in.Skill)
	sk, ok := cat.Skills[in.Skill]
	if !ok || sk.Category == domain.SkillSoft {
		return fmt.Errorf("%w: задачи пишутся для профессиональных навыков из справочника", domain.ErrValidation)
	}
	if in.Tier < skillcheck.MinTier || in.Tier > skillcheck.MaxTier {
		return fmt.Errorf("%w: tier — 2 (базовый), 3 (уверенный) или 4 (продвинутый)", domain.ErrValidation)
	}
	if len(in.Options) > 6 || utf8.RuneCountInString(in.Text) > 2000 || utf8.RuneCountInString(in.Explain) > 2000 || utf8.RuneCountInString(in.Topic) > 200 {
		return fmt.Errorf("%w: слишком длинная задача", domain.ErrValidation)
	}
	for _, o := range in.Options {
		if utf8.RuneCountInString(o) > 500 {
			return fmt.Errorf("%w: вариант ответа длиннее 500 символов", domain.ErrValidation)
		}
	}
	return nil
}

// CreateSkillQuestion сохраняет черновик задачи, написанный методистом.
func (s *Service) CreateSkillQuestion(ctx context.Context, authorID string, in SkillQuestionInput) (*SkillQuestionView, error) {
	if err := s.checkInput(ctx, &in); err != nil {
		return nil, err
	}
	if !s.allowWrite(ctx, authorID) {
		return nil, domain.ErrRateLimited
	}
	q := &storage.SkillQuestion{Skill: in.Skill, Tier: in.Tier, Topic: in.Topic, Text: in.Text, Options: in.Options, Answer: in.Answer,
		Explain: in.Explain, Source: "manual", AuthorID: authorID}
	if q.Options == nil {
		q.Options = []string{}
	}
	if err := s.store.AddSkillQuestion(ctx, q); err != nil {
		return nil, err
	}
	v, err := s.sqView(ctx, q, nil)
	return &v, err
}

// UpdateSkillQuestion правит черновик (навык не меняется).
func (s *Service) UpdateSkillQuestion(ctx context.Context, id string, in SkillQuestionInput) (*SkillQuestionView, error) {
	if !isUUID(id) {
		return nil, domain.ErrNotFound
	}
	cur, err := s.store.GetSkillQuestion(ctx, id)
	if err != nil {
		return nil, err
	}
	in.Skill = cur.Skill
	if err := s.checkInput(ctx, &in); err != nil {
		return nil, err
	}
	q := &storage.SkillQuestion{ID: id, Tier: in.Tier, Topic: in.Topic, Text: in.Text, Options: in.Options, Answer: in.Answer, Explain: in.Explain}
	if q.Options == nil {
		q.Options = []string{}
	}
	if err := s.store.UpdateSkillQuestionDraft(ctx, q); err != nil {
		if errors.Is(err, domain.ErrConflict) {
			return nil, fmt.Errorf("%w: править можно только черновик", domain.ErrConflict)
		}
		return nil, err
	}
	v, err := s.sqView(ctx, q, nil)
	return &v, err
}

// ListSkillQuestions — задачи для проверки методистом.
func (s *Service) ListSkillQuestions(ctx context.Context, status, skill string) (*SkillQuestionList, error) {
	switch status {
	case "", "draft", "approved", "rejected", "retired":
	default:
		return nil, fmt.Errorf("%w: status — draft, approved, rejected или retired", domain.ErrValidation)
	}
	list, err := s.store.ListSkillQuestions(ctx, status, strings.TrimSpace(skill), 500)
	if err != nil {
		return nil, err
	}
	res := &SkillQuestionList{Items: make([]SkillQuestionView, 0, len(list))}
	cache := map[string][]skillcheck.Question{}
	for i := range list {
		q := &list[i]
		ex, ok := cache[q.Skill]
		if !ok {
			if ex, err = s.existingFor(ctx, q.Skill); err != nil {
				return nil, err
			}
			cache[q.Skill] = ex
		}
		v, err := s.sqView(ctx, q, ex)
		if err != nil {
			return nil, err
		}
		res.Items = append(res.Items, v)
	}
	if skill != "" {
		res.Coverage = skillcheck.Count(skill)
	}
	return res, nil
}

// ReviewSkillQuestion — решение методиста: approve (в банк), reject (с комментарием), retire (снять из выдачи).
func (s *Service) ReviewSkillQuestion(ctx context.Context, reviewerID, id, decision, note string) (*SkillQuestionView, error) {
	if !isUUID(id) {
		return nil, domain.ErrNotFound
	}
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > 1000 {
		return nil, fmt.Errorf("%w: комментарий до 1000 символов", domain.ErrValidation)
	}
	q, err := s.store.GetSkillQuestion(ctx, id)
	if err != nil {
		return nil, err
	}
	var from, to string
	switch decision {
	case "approve":
		from, to = "draft", "approved"
		existing, err := s.existingFor(ctx, q.Skill)
		if err != nil {
			return nil, err
		}
		rep := skillcheck.Validate(toBank(*q), existing)
		if !rep.OK() {
			return nil, fmt.Errorf("%w: задачу нельзя одобрить: %s", domain.ErrValidation, strings.Join(rep.Errors, "; "))
		}
		if len(rep.Warnings) > 0 && note == "" {
			return nil, fmt.Errorf("%w: есть замечания проверки (%s) — исправьте задачу или объясните в комментарии, почему она верна",
				domain.ErrValidation, strings.Join(rep.Warnings, "; "))
		}
	case "reject":
		from, to = "draft", "rejected"
		if note == "" {
			return nil, fmt.Errorf("%w: при отклонении напишите, что не так — автор поправит", domain.ErrValidation)
		}
	case "retire":
		from, to = "approved", "retired"
	default:
		return nil, fmt.Errorf("%w: decision — approve, reject или retire", domain.ErrValidation)
	}
	out, err := s.store.ReviewSkillQuestion(ctx, id, from, to, reviewerID, note)
	if errors.Is(err, domain.ErrConflict) {
		return nil, fmt.Errorf("%w: задача уже в статусе «%s»", domain.ErrConflict, q.Status)
	}
	if err != nil {
		return nil, err
	}
	if to == "approved" || to == "retired" {
		if err := s.reloadSkillBank(ctx); err != nil {
			s.log.Warn("skill bank reload", "err", err)
		}
	}
	v, err := s.sqView(ctx, out, nil)
	return &v, err
}

const promptSkillQuestions = `Ты — методист образовательной платформы для студентов. Составь задачи с выбором ответа для проверки профессионального навыка.
Правила:
- ровно 4 варианта, верный один; неверные — правдоподобные ошибки, которые реально делают новички;
- все варианты примерно одной длины и одного стиля: верный нельзя угадать по длине, подробности или формулировке;
- без вариантов «все перечисленное», «ничего из перечисленного»;
- условие конкретное: ситуация из учёбы или работы, а не определение из учебника;
- explain — 1–2 предложения, почему верный ответ верен и в чём ошибка самого частого неверного;
- answer — индекс верного варианта (0–3); темы не повторяют уже существующие;
- язык — русский, тон — нейтральный.`

var tierWords = map[int]string{2: "базовый: понимание основ, первая учебная задача", 3: "уверенный: типичная рабочая задача стажёра или джуна",
	4: "продвинутый: тонкости, ошибки, выбор подхода, которые отличают опытного специалиста"}

// GenerateSkillQuestions просит LLM написать черновики; в банк они попадут только после одобрения методистом.
func (s *Service) GenerateSkillQuestions(ctx context.Context, authorID, skill string, tier, count int) ([]SkillQuestionView, error) {
	if count <= 0 {
		count = 3
	}
	if count > 5 {
		return nil, fmt.Errorf("%w: за раз — не больше 5 черновиков", domain.ErrValidation)
	}
	probe := SkillQuestionInput{Skill: skill, Tier: tier}
	if err := s.checkInput(ctx, &probe); err != nil {
		return nil, err
	}
	if !s.allowGenerate(ctx, authorID) {
		return nil, domain.ErrRateLimited
	}
	cat, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	existing, err := s.existingFor(ctx, probe.Skill)
	if err != nil {
		return nil, err
	}
	var topics []string
	seen := map[string]bool{}
	for _, q := range existing {
		if !seen[q.Topic] {
			seen[q.Topic] = true
			topics = append(topics, q.Topic)
		}
	}
	sort.Strings(topics)
	item := obj(map[string]any{
		"topic":   map[string]any{"type": "string"},
		"text":    map[string]any{"type": "string"},
		"options": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 4, "maxItems": 4},
		"answer":  map[string]any{"type": "integer", "minimum": 0, "maximum": 3},
		"explain": map[string]any{"type": "string"},
	})
	schema := obj(map[string]any{"questions": map[string]any{"type": "array", "items": item}})
	user := fmt.Sprintf("Навык: %s (%s).\nУровень: %s.\nСколько задач: %d.\nУже есть темы (не повторяй): %s.",
		cat.SkillName(probe.Skill), probe.Skill, tierWords[tier], count, strings.Join(topics, "; "))
	req := llm.Request{SystemStatic: promptSkillQuestions, Purpose: "skill_questions", Effort: "medium", MaxTokens: 4000, UserID: authorID,
		Messages: []llm.Message{{Role: "user", Content: user}}}
	ctx2, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	raw, _, err := s.llm.CompleteJSON(ctx2, req, schema)
	if errors.Is(err, llm.ErrUnsupported) {
		return nil, fmt.Errorf("%w: языковая модель не подключена — напишите задачу вручную", domain.ErrConflict)
	}
	if err != nil {
		s.log.Warn("skill questions via LLM failed", "err", err)
		return nil, fmt.Errorf("%w: не удалось получить черновики от модели, попробуйте позже", domain.ErrConflict)
	}
	drafts, err := parseDrafts(raw, count)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrConflict, err)
	}
	out := make([]SkillQuestionView, 0, len(drafts))
	for _, d := range drafts {
		q := &storage.SkillQuestion{Skill: probe.Skill, Tier: tier, Topic: d.Topic, Text: d.Text, Options: d.Options, Answer: d.Answer,
			Explain: d.Explain, Source: "llm", AuthorID: authorID}
		if err := s.store.AddSkillQuestion(ctx, q); err != nil {
			return nil, err
		}
		v, err := s.sqView(ctx, q, existing)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

type draftQ struct {
	Topic   string   `json:"topic"`
	Text    string   `json:"text"`
	Options []string `json:"options"`
	Answer  int      `json:"answer"`
	Explain string   `json:"explain"`
}

// parseDrafts разбирает ответ модели и отбрасывает явно битые черновики (их методисту не показываем).
func parseDrafts(raw json.RawMessage, limit int) ([]draftQ, error) {
	var out struct {
		Questions []draftQ `json:"questions"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("модель вернула не JSON")
	}
	var keep []draftQ
	for _, d := range out.Questions {
		if strings.TrimSpace(d.Text) == "" || len(d.Options) < 2 || len(d.Options) > 6 || d.Answer < 0 || d.Answer >= len(d.Options) ||
			utf8.RuneCountInString(d.Text) > 2000 || utf8.RuneCountInString(d.Explain) > 2000 || utf8.RuneCountInString(d.Topic) > 200 {
			continue
		}
		long := false
		for _, o := range d.Options {
			long = long || utf8.RuneCountInString(o) > 500
		}
		if long {
			continue
		}
		keep = append(keep, d)
		if len(keep) == limit {
			break
		}
	}
	if len(keep) == 0 {
		return nil, fmt.Errorf("в ответе модели нет пригодных задач")
	}
	return keep, nil
}
