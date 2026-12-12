package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/ability"
	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/officeread"
)

// AbilityImportReport — итог импорта выгрузки тестов способностей.
type AbilityImportReport struct {
	Sheets   []ability.Report `json:"sheets"`
	Imported int              `json:"imported"`
	Linked   int              `json:"linked_students"` // сколько людей из выгрузки уже связаны со студентами
	DryRun   bool             `json:"dry_run"`
}

// ImportAbilityXLSX принимает выгрузку платформы (.xlsx, лист на секцию или несколько книг по очереди).
func (s *Service) ImportAbilityXLSX(ctx context.Context, data []byte, dryRun bool) (*AbilityImportReport, error) {
	sheets, err := officeread.ReadXLSX(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrValidation, err)
	}
	rep := &AbilityImportReport{DryRun: dryRun}
	var all []ability.Result
	for _, sh := range sheets {
		res, r, err := ability.Parse(sh.Rows)
		if err != nil {
			return nil, fmt.Errorf("%w: лист «%s»: %v", domain.ErrValidation, sh.Name, err)
		}
		rep.Sheets = append(rep.Sheets, r)
		all = append(all, res...)
	}
	return s.saveAbility(ctx, all, "xlsx", rep)
}

// AbilityResultInput — результат одной попытки от платформы (интеграция).
type AbilityResultInput struct {
	PersonID    string  `json:"person_id"`
	Test        string  `json:"test"` // logic | numeric
	Attempt     int     `json:"attempt"`
	Score       float64 `json:"score"`
	MaxScore    float64 `json:"max_score"`
	CompletedAt string  `json:"completed_at"` // YYYY-MM-DD
}

var personIDRE = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

// ImportAbilityResults — то же для JSON (интеграция платформы): строгая проверка каждой записи.
func (s *Service) ImportAbilityResults(ctx context.Context, in []AbilityResultInput) (*AbilityImportReport, error) {
	if len(in) == 0 || len(in) > 10000 {
		return nil, fmt.Errorf("%w: нужно от 1 до 10000 результатов", domain.ErrValidation)
	}
	var out []ability.Result
	for i, x := range in {
		if !personIDRE.MatchString(x.PersonID) {
			return nil, fmt.Errorf("%w: результат %d: некорректный person_id", domain.ErrValidation, i+1)
		}
		if x.Test != ability.Logic && x.Test != ability.Numeric {
			return nil, fmt.Errorf("%w: результат %d: test должен быть logic или numeric", domain.ErrValidation, i+1)
		}
		if x.MaxScore <= 0 || x.Score < 0 || x.Score > x.MaxScore || x.MaxScore > 1000 {
			return nil, fmt.Errorf("%w: результат %d: баллы вне диапазона", domain.ErrValidation, i+1)
		}
		r := ability.Result{PersonID: x.PersonID, Test: x.Test, Attempt: max(1, x.Attempt), Score: x.Score, MaxScore: x.MaxScore}
		r.Percent = round2(x.Score/x.MaxScore*100*10) / 10
		if x.CompletedAt != "" {
			t, err := time.Parse("2006-01-02", x.CompletedAt)
			if err != nil {
				return nil, fmt.Errorf("%w: результат %d: completed_at в формате ГГГГ-ММ-ДД", domain.ErrValidation, i+1)
			}
			r.CompletedAt = t
		}
		out = append(out, r)
	}
	return s.saveAbility(ctx, out, "api", &AbilityImportReport{})
}

func (s *Service) saveAbility(ctx context.Context, rs []ability.Result, source string, rep *AbilityImportReport) (*AbilityImportReport, error) {
	rep.Imported = len(rs)
	if rep.DryRun {
		rep.Imported = 0
		return rep, nil
	}
	linked, err := s.store.UpsertAbilityResults(ctx, rs, source)
	if err != nil {
		return nil, err
	}
	rep.Linked = linked
	return rep, nil
}

// LinkPersonID — куратор связывает студента с его PersonId на платформе (пустая строка снимает связь).
func (s *Service) LinkPersonID(ctx context.Context, userID, personID string) error {
	personID = strings.TrimSpace(personID)
	if personID != "" && !personIDRE.MatchString(personID) {
		return fmt.Errorf("%w: person_id — до 64 символов: латиница, цифры, _ . : -", domain.ErrValidation)
	}
	if !isUUID(userID) {
		return domain.ErrNotFound
	}
	u, err := s.store.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if u.Role != domain.RoleStudent {
		return fmt.Errorf("%w: PersonId связывается только со студентом", domain.ErrValidation)
	}
	return s.store.SetPersonID(ctx, userID, personID)
}

// AbilityTest — секция теста в ответе студенту.
type AbilityTest struct {
	Test        string     `json:"test"`
	Title       string     `json:"title"`
	Done        bool       `json:"done"`
	Score       float64    `json:"score,omitempty"`
	MaxScore    float64    `json:"max_score,omitempty"`
	Percent     float64    `json:"percent,omitempty"`
	Percentile  float64    `json:"percentile,omitempty"`
	SampleSize  int        `json:"sample_size,omitempty"`
	Band        string     `json:"band,omitempty"`
	Summary     string     `json:"summary"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

type AbilityView struct {
	Linked bool          `json:"linked"` // связан ли профиль с PersonId платформы
	Tests  []AbilityTest `json:"tests"`
	Note   string        `json:"note"`
}

// MyAbility — результаты тестов способностей студента; непройденные секции показаны с подсказкой.
func (s *Service) MyAbility(ctx context.Context, userID string) (*AbilityView, error) {
	pid, err := s.store.PersonID(ctx, userID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	rs, err := s.store.AbilityResults(ctx, userID)
	if err != nil {
		return nil, err
	}
	latest := ability.Latest(rs)
	v := &AbilityView{Linked: pid != ""}
	for _, t := range []string{ability.Logic, ability.Numeric} {
		at := AbilityTest{Test: t, Title: ability.Titles[t]}
		if r, ok := latest[t]; ok {
			at.Done, at.Score, at.MaxScore, at.Percent = true, r.Score, r.MaxScore, r.Percent
			at.Percentile, at.SampleSize, at.Band = ability.Percentile(t, r.Score), ability.SampleSize(t), ability.Band(r)
			at.Summary = ability.Describe(r)
			if !r.CompletedAt.IsZero() {
				d := r.CompletedAt
				at.CompletedAt = &d
			}
		} else {
			at.Summary = "Не пройден: результат поможет точнее подобрать роли, где важна работа с " +
				map[string]string{ability.Logic: "логикой и закономерностями", ability.Numeric: "цифрами и данными"}[t] + "."
		}
		v.Tests = append(v.Tests, at)
	}
	switch {
	case !v.Linked:
		v.Note = "Профиль ещё не связан с аккаунтом платформы, поэтому результаты тестов не подтянулись. Это делает куратор."
	default:
		v.Note = "Процентиль считается по обезличенной выборке платформы; это не оценка «хорошо/плохо», а подсказка для подбора."
	}
	return v, nil
}

// abilityScores — результаты для профиля (logic / numeric → итог). Ошибки не мешают диалогу.
func (s *Service) abilityScores(ctx context.Context, userID string) map[string]domain.AbilityScore {
	rs, err := s.store.AbilityResults(ctx, userID)
	if err != nil {
		s.log.Warn("ability results", "err", err)
		return nil
	}
	if len(rs) == 0 {
		return nil
	}
	out := map[string]domain.AbilityScore{}
	for t, r := range ability.Latest(rs) {
		out[t] = domain.AbilityScore{Percent: r.Percent, Percentile: ability.Percentile(t, r.Score), Band: ability.Band(r), Summary: ability.Describe(r)}
	}
	return out
}

// abilityAssessments — результаты в виде «тестов из внешней системы» для промпта и экрана профиля.
// Шкал-навыков у них нет: на уровни навыков они не влияют.
func abilityAssessments(ab map[string]domain.AbilityScore) []domain.Assessment {
	keys := make([]string, 0, len(ab))
	for k := range ab {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []domain.Assessment
	for _, k := range keys {
		out = append(out, domain.Assessment{Source: "платформа «Пульс»", Kind: "способности: " + k, Summary: ab[k].Summary})
	}
	return out
}
