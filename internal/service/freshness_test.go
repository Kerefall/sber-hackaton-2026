package service

import (
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

func TestStepStaleAndReplacement(t *testing.T) {
	cat := compareCatalog()
	now := time.Now()
	tr := &domain.Trajectory{RoleID: "r-da", CreatedAt: now.Add(-14 * 24 * time.Hour), Steps: []domain.TrajectoryStep{
		{ID: "s1", Kind: domain.StepCourse, RefID: "c-gone", Title: "Старый SQL", Skills: []string{"sql"}, WeekFrom: 2, WeekTo: 3, Status: "todo"},
		{ID: "s2", Kind: domain.StepEvent, RefID: "e-old", Title: "Прошедшая встреча", Skills: []string{"sql"}, Status: "todo"},
		{ID: "s3", Kind: domain.StepVacancy, RefID: "v-closed", Title: "Закрытая", Status: "todo"},
		{ID: "s4", Kind: domain.StepCourse, RefID: "c-gone2", Title: "Пройдено", Status: "done"},
		{ID: "s5", Kind: domain.StepCourse, RefID: "c-py", Title: "Python для анализа", Status: "todo"},
	}}
	want := map[string]string{"s1": "unavailable", "s2": "past", "s3": "closed", "s4": "", "s5": ""}
	for _, st := range tr.Steps {
		if got := stepStale(cat, &st); got != want[st.ID] {
			t.Errorf("%s: %q, want %q", st.ID, got, want[st.ID])
		}
	}
	c := replacementFor(cat, tr, &tr.Steps[0], nil, 6, now)
	if c == nil || c.RefID != "c-sql" || c.WeekFrom != 2 || c.WeekTo != 3 {
		t.Fatalf("замена курса: %+v", c)
	}
	e := replacementFor(cat, tr, &tr.Steps[1], nil, 6, now)
	if e == nil || e.RefID != "e1" || e.WeekFrom < 3 {
		t.Fatalf("замена мероприятия: %+v", e)
	}
	v := replacementFor(cat, tr, &tr.Steps[2], nil, 6, now)
	if v == nil || (v.RefID != "v1" && v.RefID != "v2") {
		t.Fatalf("замена вакансии той же роли: %+v", v)
	}
	// отвергнутое студентом не предлагаем
	prefs := &matching.Prefs{Courses: map[string]int{"c-sql": -1}}
	if r := replacementFor(cat, tr, &tr.Steps[0], prefs, 6, now); r != nil {
		t.Fatalf("отвергнутый курс предложен: %+v", r)
	}
	// то, что уже в плане, не предлагаем повторно
	tr.Steps = append(tr.Steps, domain.TrajectoryStep{Kind: domain.StepVacancy, RefID: "v1"}, domain.TrajectoryStep{Kind: domain.StepVacancy, RefID: "v2"})
	// у шага нет навыков, вакансии той же роли уже в плане — чужую роль не предлагаем
	if r := replacementFor(cat, tr, &tr.Steps[2], nil, 6, now); r != nil {
		t.Fatalf("вакансия чужой роли без общих навыков: %+v", r)
	}
}

func TestCatalogGaps(t *testing.T) {
	gaps := catalogGaps(compareCatalog())
	has := func(kind, id string) bool {
		for _, g := range gaps {
			if g.Kind == kind && g.ID == id {
				return true
			}
		}
		return false
	}
	if !has("role_no_events", "r-ba") || has("role_no_events", "r-da") || !has("role_no_vacancies", "r-qa") || has("skill_no_course", "sql") {
		t.Fatalf("пробелы каталога: %+v", gaps)
	}
}
