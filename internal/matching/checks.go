package matching

import (
	"fmt"
	"sort"
	"strings"

	"github.com/pulse/career-assistant/internal/ability"
	"github.com/pulse/career-assistant/internal/domain"
)

// HasSkillCheck — есть ли на платформе мини-тест для подтверждения навыка (задаётся сервисом).
type HasSkillCheck func(skill string) bool

// AddChecks дополняет карту траектории по требованиям кейса:
//   - шаги-тесты: секции теста способностей, важные для роли, если их ещё нет, и мини-тест
//     для главного навыка из разрыва — чтобы план опирался на проверенный уровень;
//   - маркировку неопределённости: навыки из разрыва, по которым в каталоге нет материалов,
//     отсутствие мероприятий, нехватку данных в профиле. Ассистент не подставляет ничего
//     вне каталога, а честно говорит, чего не хватает.
//
// Функция идемпотентна: повторный вызов не дублирует шаги и пометки.
func AddChecks(cat *Catalog, c Candidate, p *domain.StudentProfile, t *domain.Trajectory, hasCheck HasSkillCheck) {
	r := c.Pick.Role
	have := map[string]bool{}
	covered := map[string]bool{}
	events := 0
	for _, st := range t.Steps {
		if st.RefID != "" {
			have[st.RefID] = true
		}
		if st.Kind == domain.StepCourse || st.Kind == domain.StepEvent {
			for _, s := range st.Skills {
				covered[s] = true
			}
		}
		if st.Kind == domain.StepEvent {
			events++
		}
	}
	var notes []domain.Uncertainty
	add := func(st domain.TrajectoryStep) {
		if have[st.RefID] {
			return
		}
		have[st.RefID] = true
		st.WeekFrom, st.WeekTo = 1, 1
		t.Steps = append(t.Steps, st)
	}

	for _, test := range MissingAbilityTests(p.Abilities, r.Area) {
		what := map[string]string{ability.Logic: "логикой и закономерностями", ability.Numeric: "цифрами и данными"}[test]
		add(domain.TrajectoryStep{
			Kind: domain.StepTest, RefID: "ability:" + test, Title: ability.Titles[test],
			Description: fmt.Sprintf("Тест платформы. В роли «%s» много работы с %s — результат покажет, насколько это твоё, и уточнит подбор.", r.Title, what),
		})
		notes = append(notes, domain.Uncertainty{Kind: "no_ability_test",
			Text:       fmt.Sprintf("Нет результата «%s»: соответствие роли посчитано без него.", ability.Titles[test]),
			Suggestion: "Пройди тест — оценка станет точнее."})
	}
	if hasCheck != nil {
		for _, g := range c.Pick.Gaps {
			if !hasCheck(g.Skill) {
				continue
			}
			add(domain.TrajectoryStep{
				Kind: domain.StepTest, RefID: "skillcheck:" + g.Skill, Title: "Проверка навыка: " + cat.SkillName(g.Skill),
				Description: "Мини-тест из 6 задач трёх уровней: покажет твой реальный уровень, чтобы не учить то, что уже знаешь.",
				Skills:      []string{g.Skill},
			})
			break
		}
	}

	// разрывы без материалов в каталоге: три самых важных
	gaps := append([]domain.SkillGap(nil), c.Pick.Gaps...)
	sort.SliceStable(gaps, func(i, j int) bool {
		return gaps[i].Weight*(gaps[i].Required-gaps[i].Current) > gaps[j].Weight*(gaps[j].Required-gaps[j].Current)
	})
	var missing []string
	for _, g := range gaps {
		if covered[g.Skill] || len(missing) == 3 {
			continue
		}
		if !cat.HasMaterial(g.Skill) {
			missing = append(missing, g.Skill)
			notes = append(notes, domain.Uncertainty{Kind: "no_catalog_material", Skill: g.Skill,
				Text:       fmt.Sprintf("В каталоге платформы нет материалов по навыку «%s», поэтому шага для него в плане нет.", cat.SkillName(g.Skill)),
				Suggestion: "Мы не подставляем курсы со стороны. Спроси карьерного консультанта или загляни позже — каталог пополняется."})
		}
	}
	if events == 0 && len(c.Events) == 0 {
		notes = append(notes, domain.Uncertainty{Kind: "no_events",
			Text:       "Сейчас в каталоге нет подходящих мероприятий с экспертами по этому направлению.",
			Suggestion: "Встречи появляются в разделе мероприятий — вернись к плану позже, он перестроится."})
	}
	if p.Completeness < 0.5 {
		text := fmt.Sprintf("План построен по неполному профилю (заполнено %d%%).", int(p.Completeness*100))
		if len(p.Missing) > 0 {
			n := min(3, len(p.Missing))
			text += " Не хватает: " + strings.Join(p.Missing[:n], ", ") + "."
		}
		notes = append(notes, domain.Uncertainty{Kind: "low_profile_data", Text: text,
			Suggestion: "Расскажи о себе ассистенту ещё немного — гипотезы станут точнее."})
	}
	t.Uncertainty = notes

	sort.SliceStable(t.Steps, func(i, j int) bool { return t.Steps[i].WeekFrom < t.Steps[j].WeekFrom })
	for i := range t.Steps {
		t.Steps[i].Order = i + 1
	}
}
