package service

import (
	"strings"
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

func testExplainer(p *domain.StudentProfile) *explainer {
	cat := compareCatalog()
	skills := map[string]float64{"sql": 1}
	return &explainer{cat: cat, p: p, skills: skills, now: time.Now(), ranked: matching.RankRolesWith(cat, p, skills, nil)}
}

func reasonsText(e *Explanation) string {
	var b strings.Builder
	for _, r := range e.Reasons {
		b.WriteString(r.Type + ": " + r.Text + "\n")
	}
	return b.String()
}

func TestExplainCourseClosesGap(t *testing.T) {
	x := testExplainer(&domain.StudentProfile{Interests: []string{"анализ данных"}, WeeklyHours: 6, PreferFormat: "online"})
	e, err := x.course("c-sql")
	if err != nil {
		t.Fatal(err)
	}
	txt := reasonsText(e)
	if !strings.Contains(txt, "plus: Закрывает разрыв по навыку «SQL»") || !strings.Contains(txt, "около 2 недель при ваших 6 ч") {
		t.Fatalf("доводы курса:\n%s", txt)
	}
	if e.ForRole == nil || e.Fit == "low" {
		t.Fatalf("курс должен подходить: %+v", e)
	}
}

func TestExplainDislikedRoleAndCourse(t *testing.T) {
	p := &domain.StudentProfile{Ratings: &domain.RatingPrefs{Roles: map[string]int{"r-da": -1}, Courses: map[string]int{"c-py": -1}}}
	x := testExplainer(p)
	e, err := x.role("r-da")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reasonsText(e), "minus: Вы отметили, что роль не нравится") {
		t.Fatalf("дизлайк роли не объяснён:\n%s", reasonsText(e))
	}
	if !strings.Contains(reasonsText(e), "Python (сейчас 0, нужно 2)") {
		t.Fatalf("разрывы роли не названы:\n%s", reasonsText(e))
	}
	c, _ := x.course("c-py")
	if !strings.Contains(reasonsText(c), "курс не нравится") {
		t.Fatalf("дизлайк курса не объяснён:\n%s", reasonsText(c))
	}
	// отвергнутая роль не считается «вашей»: Python нужен только ей, разрыва нет
	if strings.Contains(reasonsText(c), "Закрывает разрыв") {
		t.Fatalf("курс для отвергнутой роли не должен закрывать разрыв:\n%s", reasonsText(c))
	}
}

func TestExplainOnlineOnlyAndVacancy(t *testing.T) {
	x := testExplainer(&domain.StudentProfile{PreferFormat: "online", City: "Казань"})
	x.cat.Courses[0].Format = "offline"
	e, _ := x.course("c-sql")
	if !strings.Contains(reasonsText(e), "minus: Курс очный, а вы учитесь только онлайн") {
		t.Fatalf("формат не объяснён:\n%s", reasonsText(e))
	}
	ev, err := x.event("e1")
	if err != nil || ev.ForRole == nil || ev.ForRole.ID != "r-da" {
		t.Fatalf("мероприятие: %+v %v", ev, err)
	}
	if _, err := x.vacancy("нет-такой"); err == nil {
		t.Fatal("ожидали not found")
	}
}
