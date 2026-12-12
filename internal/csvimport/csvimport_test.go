package csvimport

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/text/encoding/charmap"

	"github.com/pulse/career-assistant/internal/domain"
)

func norm(s string) (string, bool) {
	m := map[string]string{"sql": "sql", "python": "python", "питон": "python", "power bi": "power_bi", "коммуникация": "communication"}
	id, ok := m[strings.ToLower(strings.TrimSpace(s))]
	return id, ok
}

func TestTemplatesParse(t *testing.T) {
	for _, k := range Kinds {
		tpl, err := Template(k)
		if err != nil {
			t.Fatal(err)
		}
		res, err := Parse(k, []byte(tpl), norm)
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		if len(res.Errors) != 0 || res.Rows != 1 || len(res.Ignored) != 0 {
			t.Fatalf("%s: шаблон должен разбираться без ошибок: %+v", k, res)
		}
	}
}

func TestCoursesExcelRussian(t *testing.T) {
	// Excel в русской локали: «;», Windows-1251, десятичная запятая, даты дд.мм.гггг
	src := "Название;Организатор;Формат;Часы;Навыки;Ссылка;Старт;Активен;Примечание\r\n" +
		"SQL для аналитиков;Пульс;Онлайн;24;SQL:2, Питон:1,5;https://x.ru/sql;01.02.2027;да;внутреннее\r\n" +
		";;;;;;;;\r\n" +
		"Курс без навыков;Пульс;online;10;;;;;\r\n" +
		"Плохой курс;Пульс;телепатия;-5;SQL:abc;ftp://x;31.31.2027;может;\r\n"
	data, _ := charmap.Windows1251.NewEncoder().Bytes([]byte(src))
	res, err := Parse("courses", data, norm)
	if err != nil {
		t.Fatal(err)
	}
	if res.Encoding != "windows-1251" || res.Delimiter != ";" || res.Rows != 3 || len(res.Courses) != 1 {
		t.Fatalf("разбор: %+v", res)
	}
	c := res.Courses[0]
	if c.Title != "SQL для аналитиков" || c.Format != "online" || c.DurationHours != 24 || !c.IsActive || c.StartsAt == nil ||
		len(c.Skills) != 2 || c.Skills[1].Skill != "python" || c.Skills[1].Gain != 1.5 {
		t.Fatalf("курс: %+v", c)
	}
	if len(res.Ignored) != 1 || res.Ignored[0] != "Примечание" {
		t.Fatalf("лишняя колонка: %v", res.Ignored)
	}
	byLine := map[int][]string{}
	for _, e := range res.Errors {
		byLine[e.Line] = append(byLine[e.Line], e.Column)
	}
	if len(byLine[4]) != 1 || byLine[4][0] != "skills" {
		t.Fatalf("строка 4 — нет навыков: %v", byLine)
	}
	want := map[string]bool{"format": true, "duration_hours": true, "skills": true, "url": true, "starts_at": true, "is_active": true}
	for _, col := range byLine[5] {
		delete(want, col)
	}
	if len(want) != 0 {
		t.Fatalf("строка 5 — не все ошибки найдены, нет: %v (есть %v)", want, byLine[5])
	}
}

func TestRolesAndVacancies(t *testing.T) {
	res, err := Parse("roles", []byte("title,skills,tags\nBI,\"SQL:3:1, Power BI:4, Квантовая магия:2:0.5\",\"данные|визуализация\"\nX,SQL:9,\n"), norm)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Roles) != 1 || len(res.Roles[0].Skills) != 3 || res.Roles[0].Skills[1].Weight != 0.7 ||
		res.Roles[0].Skills[2].Skill != "Квантовая магия" || len(res.Roles[0].Tags) != 2 {
		t.Fatalf("роль: %+v", res.Roles)
	}
	if len(res.Errors) != 1 || res.Errors[0].Line != 3 {
		t.Fatalf("уровень 9 — ошибка: %+v", res.Errors)
	}
	v, err := Parse("vacancies", []byte("Название\tКомпания\tРоль\tУровень\n Стажёр \tАльфа\tbi\tстажировка\n"), norm)
	if err != nil || len(v.Vacancies) != 1 || v.Vacancies[0].RoleRef != "bi" || v.Vacancies[0].Level != "internship" || v.Delimiter != "tab" {
		t.Fatalf("вакансия: %v %+v", err, v)
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]string{
		"нет обязательных колонок": "название;формат\nКурс;online\n",
		"пустой":           "  \n",
		"только заголовок": "название;навыки\n",
		"колонка дважды":   "название;title;навыки\nA;B;SQL\n",
	}
	for name, src := range cases {
		if _, err := Parse("courses", []byte(src), norm); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: ждали ошибку валидации, got %v", name, err)
		}
	}
	if _, err := Parse("bananas", []byte("a\n1\n"), norm); !errors.Is(err, domain.ErrValidation) {
		t.Error("неизвестный вид")
	}
}

func TestEventsDates(t *testing.T) {
	res, err := Parse("events", []byte("название;дата;роли;навыки\nМитап;15.02.2027 18:30;bi, 11111111-1111-1111-1111-111111111111;sql, питон\n"), norm)
	if err != nil || len(res.Events) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
	e := res.Events[0]
	if e.StartsAt.UTC().Hour() != 15 || len(e.RoleIDs) != 2 || e.Skills[1] != "python" {
		t.Fatalf("мероприятие: %+v (время по Москве → 15:30 UTC)", e)
	}
}

func TestStableIDWithoutCodeColumn(t *testing.T) {
	src := []byte("название;организатор;навыки\nSQL с нуля;Пульс;SQL:2\n")
	a, _ := Parse("courses", src, norm)
	b, _ := Parse("courses", src, norm)
	if a.Courses[0].ExternalID == "" || a.Courses[0].ExternalID != b.Courses[0].ExternalID || a.Courses[0].ExternalID != "csv:course:sql_с_нуля:пульс" {
		t.Fatalf("код: %q", a.Courses[0].ExternalID)
	}
	c, _ := Parse("courses", []byte("код;название;навыки\nX-1;SQL;SQL\n"), norm)
	if c.Courses[0].ExternalID != "X-1" {
		t.Fatal("явный код сохраняется")
	}
}
