package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Fuzz-тесты разборщиков свободного текста студента: не паникуют и не выдают мусор.

func FuzzParseResume(f *testing.F) {
	cat := compareCatalog()
	for _, s := range []string{
		"Иван Петров\nОбразование\nМГУ, экономический факультет, 3 курс\nНавыки\nSQL — уверенно\nExcel: продвинутый\nОпыт\n2024 — стажёр-аналитик",
		"Навыки: Python, Git, Docker\nПроекты\n- Бот для Telegram (github.com/x/y)",
		"", "\n\n\n", "Навыки\n" + strings.Repeat("SQL, ", 500),
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > 1<<15 {
			return
		}
		r := ParseResume(cat, text)
		if r.CourseYear < 0 || r.CourseYear > 10 {
			t.Fatalf("курс %d", r.CourseYear)
		}
		for _, s := range r.Skills {
			if s.Level < 0 || s.Level > 5 {
				t.Fatalf("уровень навыка %v вне 0..5", s.Level)
			}
		}
		if !utf8.ValidString(r.About) || !utf8.ValidString(r.City) {
			t.Fatal("битая строка в результате")
		}
	})
}

func FuzzParseVacancy(f *testing.F) {
	cat := compareCatalog()
	for _, s := range []string{
		"Стажёр-аналитик данных\nКомпания: Альфа\nТребования:\n- SQL, Python\n- опыт от 1 года\nЗарплата от 60 000 до 80 000 ₽\nУдалённо",
		"Junior frontend\nот 3 лет опыта\nз/п 200к-300к", "", "Требования\n\n\n-", "до 1 000 000 000 000 000 руб",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > 1<<15 {
			return
		}
		v := ParseVacancy(cat, text)
		if v.SalaryFrom < 0 || v.SalaryTo < 0 || v.Experience < 0 || v.Experience > 50 {
			t.Fatalf("числа вне разумного: %+v", v)
		}
		if v.SalaryFrom > 0 && v.SalaryTo > 0 && v.SalaryFrom > v.SalaryTo {
			t.Fatalf("вилка перевёрнута: %d > %d", v.SalaryFrom, v.SalaryTo)
		}
	})
}

// FuzzChatPhrases — распознавание фраз в чате работает на любом вводе.
func FuzzChatPhrases(f *testing.F) {
	for _, s := range []string{"меня взяли на стажировку", "давай порепетируем собеседование", "стоп", "не взяли(", "ё?", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if h := detectOutcome(text); h != nil && outcomeNames[h.Kind] == "" {
			t.Fatalf("неизвестный вид итога %q", h.Kind)
		}
		_ = detectRejection(text)
		_ = wantsInterview(text)
		_ = wantsInterviewStop(text)
		_ = looksLikeResume(text)
	})
}

// FuzzParseDrafts — ответ модели с черновиками задач может быть любым JSON.
func FuzzParseDrafts(f *testing.F) {
	f.Add(`{"questions":[{"topic":"t","text":"Какой оператор?","options":["a","b","c","d"],"answer":0,"explain":"x"}]}`)
	f.Add(`[]`)
	f.Add(`{"questions":[{"answer":99,"options":null}]}`)
	f.Add(`null`)
	f.Fuzz(func(t *testing.T, raw string) {
		if !json.Valid([]byte(raw)) {
			return
		}
		qs, err := parseDrafts(json.RawMessage(raw), 5)
		if err != nil {
			return
		}
		if len(qs) > 5 {
			t.Fatalf("черновиков %d больше лимита", len(qs))
		}
	})
}

// FuzzApplicationInputs — ссылки и даты из формы трекера откликов.
func FuzzApplicationInputs(f *testing.F) {
	for _, s := range []string{"https://hh.ru/vacancy/1", "javascript:alert(1)", "2026-12-15", "2026-12-15T10:00:00+03:00", "", "http://[::1"} {
		f.Add(s)
	}
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, s string) {
		if u, err := cleanURL(s); err == nil && u != "" && !strings.HasPrefix(strings.ToLower(u), "http://") && !strings.HasPrefix(strings.ToLower(u), "https://") {
			t.Fatalf("пропущена ссылка не http(s): %q", u)
		}
		if tm, err := parseNextStep(s, now); err == nil && tm != nil && (tm.Before(now.Add(-48*time.Hour)) || tm.After(now.AddDate(1, 0, 0))) {
			t.Fatalf("дата вне окна: %v", tm)
		}
	})
}
