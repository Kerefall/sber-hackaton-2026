package semantic

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/matching"
)

func testCatalog() *matching.Catalog {
	skills := []domain.Skill{
		{ID: "sql", Name: "SQL", Category: domain.SkillHard, Aliases: []string{"PostgreSQL"}},
		{ID: "python", Name: "Python", Category: domain.SkillHard, Aliases: []string{"питон"}},
		{ID: "figma", Name: "Figma", Category: domain.SkillHard},
		{ID: "communication", Name: "Коммуникация", Category: domain.SkillSoft, Aliases: []string{"общение"}},
		{ID: "recruiting", Name: "Рекрутинг", Category: domain.SkillHard, Aliases: []string{"подбор персонала"}},
	}
	roles := []domain.JobRole{
		{ID: "analyst", Title: "Аналитик данных", Area: "data", Description: "Собирает данные, строит отчёты и дашборды, ищет закономерности в цифрах.",
			Skills: []domain.RequiredSkill{{Skill: "sql", Level: 3}, {Skill: "python", Level: 2}}, Tags: []string{"анализ данных", "математика"}},
		{ID: "ux", Title: "UX/UI-дизайнер", Area: "design", Description: "Проектирует интерфейсы и прототипы, рисует макеты в Figma.",
			Skills: []domain.RequiredSkill{{Skill: "figma", Level: 3}}, Tags: []string{"дизайн", "творчество"}},
		{ID: "hr", Title: "HR-специалист", Area: "hr", Description: "Подбирает сотрудников, проводит собеседования, общается с кандидатами.",
			Skills: []domain.RequiredSkill{{Skill: "recruiting", Level: 2}, {Skill: "communication", Level: 3}}, Tags: []string{"общение с людьми"}},
		{ID: "backend", Title: "Backend-разработчик", Area: "it", Description: "Пишет серверный код и API на Python и Go.",
			Skills: []domain.RequiredSkill{{Skill: "python", Level: 3}}, Tags: []string{"программирование"}},
	}
	courses := []domain.Course{
		{ID: "c-sql", Title: "SQL для анализа данных", Description: "Запросы, агрегаты, отчёты", Format: "online", IsActive: true,
			Skills: []domain.CourseSkill{{Skill: "sql", Gain: 2}}},
		{ID: "c-figma", Title: "Figma с нуля", Description: "Макеты и прототипы интерфейсов", Format: "offline", IsActive: true,
			Skills: []domain.CourseSkill{{Skill: "figma", Gain: 2}}},
		{ID: "c-old", Title: "Архивный курс по SQL", IsActive: false, Skills: []domain.CourseSkill{{Skill: "sql", Gain: 1}}},
	}
	events := []domain.Event{
		{ID: "e-past", Title: "Прошедший митап аналитиков", StartsAt: time.Now().Add(-48 * time.Hour)},
		{ID: "e-hr", Title: "Встреча с HR-директором", Description: "Как устроен найм", StartsAt: time.Now().Add(72 * time.Hour),
			Format: "online", RoleIDs: []string{"hr"}},
	}
	return matching.NewCatalog(skills, roles, courses, events, nil)
}

func newTestEngine(t *testing.T) (*Engine, *matching.Catalog) {
	t.Helper()
	cat := testCatalog()
	e := NewEngine(NewLocal(1024), NewMemory(), 0.08, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := e.Sync(context.Background(), cat, false); err != nil {
		t.Fatal(err)
	}
	return e, cat
}

func TestLocalEmbedderIsNormalizedAndDeterministic(t *testing.T) {
	l := NewLocal(256)
	v, _ := l.Embed(context.Background(), []string{"Люблю анализировать данные", "Люблю анализировать данные"}, Query)
	if len(v[0]) != 256 {
		t.Fatalf("dim = %d", len(v[0]))
	}
	if c := Cosine(v[0], v[1]); c < 0.9999 {
		t.Fatalf("not deterministic: %v", c)
	}
	if c := Cosine(v[0], v[0]); c < 0.9999 || c > 1.0001 {
		t.Fatalf("not normalized: %v", c)
	}
}

// Разные слова одного смысла сближаются через понятия словаря и словоформы.
func TestLocalEmbedderCapturesMeaning(t *testing.T) {
	l := NewLocal(1024)
	v, _ := l.Embed(context.Background(), []string{
		"мне нравится копаться в цифрах и таблицах",
		"Аналитик данных: отчёты, SQL, дашборды, статистика",
		"Дизайнер интерфейсов рисует макеты в Figma",
	}, Query)
	data, design := Cosine(v[0], v[1]), Cosine(v[0], v[2])
	if data <= design {
		t.Fatalf("expected data role closer: data=%.3f design=%.3f", data, design)
	}
}

func TestSearchFindsByMeaningAndExplains(t *testing.T) {
	e, cat := newTestEngine(t)
	res, err := e.Search(context.Background(), cat, "хочу рисовать интерфейсы для приложений", SearchOptions{Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) == 0 || res[0].ID != "ux" && res[0].ID != "c-figma" {
		t.Fatalf("expected design items first, got %+v", res)
	}
	found := false
	for _, r := range res {
		for _, tp := range r.MatchedTopics {
			if tp == "дизайн" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("expected 'дизайн' topic in explanation: %+v", res)
	}
}

func TestSearchRespectsKindsFormatAndActiveItems(t *testing.T) {
	e, cat := newTestEngine(t)
	res, _ := e.Search(context.Background(), cat, "курс по SQL и отчётам", SearchOptions{Kinds: []string{KindCourse}, Limit: 10})
	for _, r := range res {
		if r.Kind != KindCourse {
			t.Fatalf("unexpected kind %s", r.Kind)
		}
		if r.ID == "c-old" {
			t.Fatal("inactive course must not be returned")
		}
	}
	if len(res) == 0 || res[0].ID != "c-sql" {
		t.Fatalf("expected c-sql first: %+v", res)
	}
	if len(res[0].MatchedSkills) == 0 {
		t.Fatalf("expected matched skill SQL: %+v", res[0])
	}
	res, _ = e.Search(context.Background(), cat, "макеты интерфейсов", SearchOptions{Kinds: []string{KindCourse}, Format: "online"})
	for _, r := range res {
		if r.ID == "c-figma" {
			t.Fatal("offline course must be filtered by format=online")
		}
	}
	res, _ = e.Search(context.Background(), cat, "митап аналитиков", SearchOptions{Kinds: []string{KindEvent}})
	for _, r := range res {
		if r.ID == "e-past" {
			t.Fatal("past event must not be returned")
		}
	}
}

func TestSyncIsIncremental(t *testing.T) {
	e, cat := newTestEngine(t)
	rep, err := e.Sync(context.Background(), cat, false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Embedded != 0 || rep.Deleted != 0 {
		t.Fatalf("second sync should be a no-op: %+v", rep)
	}
	// роль удалена из каталога — её вектор удаляется из индекса
	roles := cat.Roles[:3]
	cat2 := matching.NewCatalog(nil, roles, nil, nil, nil)
	rep, _ = e.Sync(context.Background(), cat2, false)
	if rep.Deleted == 0 {
		t.Fatalf("expected stale vectors removed: %+v", rep)
	}
	rep, _ = e.Sync(context.Background(), cat2, true)
	if rep.Embedded != rep.Total {
		t.Fatalf("force must re-embed everything: %+v", rep)
	}
}

func TestSimilarExcludesSelf(t *testing.T) {
	e, cat := newTestEngine(t)
	res, err := e.Similar(context.Background(), cat, Key{KindRole, "analyst"}, SearchOptions{Kinds: []string{KindCourse, KindRole}, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.ID == "analyst" {
			t.Fatal("item must not be similar to itself")
		}
	}
	if len(res) == 0 || res[0].ID != "c-sql" {
		t.Fatalf("expected SQL course closest to analyst role: %+v", res)
	}
	if _, err := e.Similar(context.Background(), cat, Key{KindRole, "nope"}, SearchOptions{}); err != domain.ErrNotFound {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestRoleAffinityAndRescale(t *testing.T) {
	e, cat := newTestEngine(t)
	aff, err := e.RoleAffinity(context.Background(), cat, "обожаю общаться с людьми и помогать находить работу")
	if err != nil {
		t.Fatal(err)
	}
	sc := Rescale(aff, 0.01)
	if sc == nil || sc["hr"] != 1 {
		t.Fatalf("expected HR closest: raw=%v scaled=%v", aff, sc)
	}
	if Rescale(map[string]float64{"a": 0.5, "b": 0.5, "c": 0.5}, 0.01) != nil {
		t.Fatal("flat affinity carries no signal and must be ignored")
	}
}

func TestSuggestSkills(t *testing.T) {
	e, cat := newTestEngine(t)
	sug, err := e.SuggestSkills(context.Background(), cat, []string{"Подбор персонала и найм", "Квантовая хромодинамика"}, 0.28)
	if err != nil {
		t.Fatal(err)
	}
	if s := sug["Подбор персонала и найм"]; len(s) == 0 || s[0].ID != "recruiting" {
		t.Fatalf("expected recruiting suggestion: %+v", sug)
	}
	if len(sug["Квантовая хромодинамика"]) != 0 {
		t.Fatalf("unrelated name must get no suggestions: %+v", sug)
	}
}

func TestLexicalSearchFallback(t *testing.T) {
	cat := testCatalog()
	res := LexicalSearch(cat, "проводить собеседования с кандидатами", SearchOptions{})
	if len(res) == 0 || res[0].ID != "hr" {
		t.Fatalf("expected HR role: %+v", res)
	}
}

func TestStem(t *testing.T) {
	same := [][2]string{{"аналитик", "аналитика"}, {"аналитики", "аналитик"}, {"данные", "данных"}, {"цифрах", "цифры"}}
	for _, p := range same {
		if Stem(p[0]) != Stem(p[1]) {
			t.Errorf("%s/%s: %s != %s", p[0], p[1], Stem(p[0]), Stem(p[1]))
		}
	}
	if Stem("интерфейсы") == Stem("интересы") {
		t.Errorf("интерфейсы and интересы must differ: %s", Stem("интерфейсы"))
	}
}
