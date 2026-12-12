package matching

import (
	"testing"

	"github.com/pulse/career-assistant/internal/domain"
)

func scoreOf(ms []RoleMatch, id string) RoleMatch {
	for _, m := range ms {
		if m.RoleID == id {
			return m
		}
	}
	return RoleMatch{}
}

func TestRoleFeedbackShiftsRanking(t *testing.T) {
	c := testCatalog()
	skills := map[string]float64{"sql": 3, "python": 2}
	base := &domain.StudentProfile{Interests: []string{"анализ данных"}}
	before := scoreOf(RankRoles(c, base, skills), "r1").Score

	liked := *base
	liked.Ratings = &domain.RatingPrefs{Roles: map[string]int{"r1": 1}}
	if m := scoreOf(RankRoles(c, &liked, skills), "r1"); m.Score <= before || m.Breakdown["feedback"] != feedbackRoleLike {
		t.Fatalf("лайк роли поднимает балл: %v → %v %v", before, m.Score, m.Breakdown)
	}
	disliked := *base
	disliked.Ratings = &domain.RatingPrefs{Roles: map[string]int{"r1": -1}, Plans: map[string]int{"r1": -1}}
	m := scoreOf(RankRoles(c, &disliked, skills), "r1")
	if m.Breakdown["feedback"] != feedbackRoleDislike+feedbackPlanDislike || m.Score >= before {
		t.Fatalf("дизлайк роли и плана опускает балл: %v → %v %v", before, m.Score, m.Breakdown)
	}
	// роль с дизлайком не попадает в новые траектории
	for _, cand := range BuildCandidates(c, &disliked, skills, 3, nil) {
		if cand.Pick.RoleID == "r1" {
			t.Fatal("роль с дизлайком предложена в траектории")
		}
	}
	// дизлайк плана (не роли) только опускает
	planOnly := *base
	planOnly.Ratings = &domain.RatingPrefs{Plans: map[string]int{"r1": -1}}
	found := false
	for _, cand := range BuildCandidates(c, &planOnly, skills, 3, nil) {
		found = found || cand.Pick.RoleID == "r1"
	}
	if !found {
		t.Fatal("дизлайк траектории не должен исключать роль целиком")
	}
}

func TestPersonalItemRatings(t *testing.T) {
	c := testCatalog()
	gaps := []domain.SkillGap{{Skill: "sql", Current: 1, Required: 3, Weight: 1}, {Skill: "python", Current: 0, Required: 2, Weight: 0.7}}
	p := &domain.StudentProfile{PreferFormat: "online", Ratings: &domain.RatingPrefs{Courses: map[string]int{"c1": -1}}}
	for _, r := range PickCoursesFor(c, gaps, p, 5) {
		if r.ID == "c1" {
			t.Fatal("курс с дизлайком предложен снова")
		}
	}
	if evs := PickEvents(c, "r1", nil, 30*24*3600e9, 3, &domain.StudentProfile{Ratings: &domain.RatingPrefs{Events: map[string]int{"e1": -1}}}); len(evs) != 0 {
		t.Fatalf("мероприятие с дизлайком предложено: %v", evs)
	}
	pv := &domain.StudentProfile{Ratings: &domain.RatingPrefs{Vacancies: map[string]int{"v1": -1}}}
	if vs := PickVacancies(c, "r1", map[string]float64{}, pv, 3); len(vs) != 0 {
		t.Fatalf("вакансия с дизлайком предложена: %v", vs)
	}
}

func TestSharedCourseRatings(t *testing.T) {
	c := testCatalog()
	// два равноценных курса по SQL: c1 и c5
	c.Courses = append(c.Courses, domain.Course{ID: "c5", Title: "SQL 2", IsActive: true, DurationHours: 20, Format: "online",
		Skills: []domain.CourseSkill{{Skill: "sql", Gain: 2}}})
	c.courseByID["c5"] = &c.Courses[len(c.Courses)-1]
	gaps := []domain.SkillGap{{Skill: "sql", Current: 1, Required: 3, Weight: 1}}
	first := func() string { return PickCourses(c, gaps, "online", 1)[0].ID }
	if first() != "c1" {
		t.Fatalf("без оценок — первый по порядку, got %s", first())
	}
	c.SetRatings(map[string]Rating{"course:c1": {Likes: 0, Dislikes: 2}})
	if first() != "c1" {
		t.Fatal("двух голосов мало, чтобы менять подбор")
	}
	c.SetRatings(map[string]Rating{"course:c1": {Likes: 1, Dislikes: 6}})
	if first() != "c5" {
		t.Fatal("курс, который многие оценили плохо, уступает равноценному")
	}
	if q, ok := (Rating{Likes: 1, Dislikes: 6}).Quality(); !ok || q >= 0.5 {
		t.Fatalf("quality %v %v", q, ok)
	}
	if f := (Rating{Likes: 100, Dislikes: 0}).factor(); f > 1.3 {
		t.Fatalf("общий рейтинг ограничен: %v", f)
	}
}

func TestOnlineOnlyExcludesOffline(t *testing.T) {
	c := testCatalog()
	c.Events = append(c.Events, domain.Event{ID: "e3", Title: "Очный митап", StartsAt: c.Events[0].StartsAt, RoleIDs: []string{"r1"}, Format: "offline"})
	gaps := []domain.SkillGap{{Skill: "figma", Current: 0, Required: 3, Weight: 1}}
	online := &domain.StudentProfile{PreferFormat: "online"}
	if recs := PickCoursesFor(c, gaps, online, 3); len(recs) != 0 {
		t.Fatalf("очный курс Figma предложен студенту «только онлайн»: %+v", recs)
	}
	if recs := PickCoursesFor(c, gaps, &domain.StudentProfile{PreferFormat: "any"}, 3); len(recs) != 1 {
		t.Fatal("без ограничения очный курс доступен")
	}
	for _, e := range PickEvents(c, "r1", nil, 30*24*3600e9, 5, online) {
		if e.Format == "offline" {
			t.Fatal("очное мероприятие предложено студенту «только онлайн»")
		}
	}
}
