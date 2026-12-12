package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/xlsx"
)

// Выгрузка отчётов куратора в Excel: одна книга, листы по выбору.

// ReportSheets — доступные листы в порядке книги.
var ReportSheets = []struct {
	Key   string `json:"key"`
	Title string `json:"title"`
}{
	{"overview", "Обзор"},
	{"students", "Студенты"},
	{"risks", "Риски"},
	{"outcomes", "Итоги по ролям"},
	{"applications", "Отклики"},
	{"cohorts", "Когорты"},
	{"gaps", "Разрывы навыков"},
	{"demand", "Спрос на каталог"},
}

var outcomeRu = map[string]string{"job": "работа", "offer": "оффер", "internship": "стажировка", "interview": "собеседование"}
var riskRu = map[string]string{RiskHigh: "высокий", RiskMedium: "средний", RiskLow: "низкий"}

// ReportWorkbook собирает книгу; sheets пусто — все листы.
func (s *Service) ReportWorkbook(ctx context.Context, sheets []string) (*xlsx.Book, error) {
	want := map[string]bool{}
	for _, k := range sheets {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		known := false
		for _, rs := range ReportSheets {
			known = known || rs.Key == k
		}
		if !known {
			keys := make([]string, len(ReportSheets))
			for i, rs := range ReportSheets {
				keys[i] = rs.Key
			}
			return nil, fmt.Errorf("%w: неизвестный лист %q; доступны: %s", domain.ErrValidation, k, strings.Join(keys, ", "))
		}
		want[k] = true
	}
	all := len(want) == 0
	book := &xlsx.Book{}
	for _, rs := range ReportSheets {
		if !all && !want[rs.Key] {
			continue
		}
		var err error
		switch rs.Key {
		case "overview":
			err = s.reportOverview(ctx, book.Add(rs.Title, []string{"Показатель", "Значение"}))
		case "students":
			err = s.reportStudents(ctx, book.Add(rs.Title, []string{"Студент", "Email", "Зарегистрирован", "Вуз", "Город", "Курс",
				"Заполненность профиля", "Активный план", "Шагов сделано", "Шагов всего", "Последняя активность", "Лучший итог",
				"Откликов", "Открытых задач куратора"}))
		case "risks":
			err = s.reportRisks(ctx, book.Add(rs.Title, []string{"Студент", "Email", "Уровень", "Дней без активности", "Причины",
				"Что сделать", "Куратор связался", "Комментарий куратора"}))
		case "outcomes":
			err = s.reportOutcomes(ctx, book.Add(rs.Title, []string{"Роль", "Приняли план", "Получили стажировку/оффер/работу",
				"Конверсия", "В той же роли", "Медиана дней до итога"}))
		case "applications":
			err = s.reportApplications(ctx, book.Add(rs.Title, []string{"Компания", "Откликов", "Дошли до собеседования", "Дошли до оффера"}))
		case "cohorts":
			err = s.reportCohorts(ctx, book.Add(rs.Title, []string{"Неделя регистрации", "Студентов", "Неделя 1", "Неделя 2",
				"Неделя 4", "Неделя 8", "Приняли план", "Стажировка/оффер/работа"}))
		case "gaps":
			err = s.reportGaps(ctx, book.Add(rs.Title, []string{"Навык", "Студентов с разрывом", "Средний разрыв, уровней"}))
		case "demand":
			err = s.reportDemand(ctx, book.Add(rs.Title, []string{"Вид", "Название", "В планах", "Пройдено", "Доля пройденных"}))
		}
		if err != nil {
			return nil, err
		}
	}
	return book, nil
}

func (s *Service) reportOverview(ctx context.Context, sh *xlsx.Sheet) error {
	o, err := s.Overview(ctx)
	if err != nil {
		return err
	}
	f, err := s.Funnel(ctx)
	if err != nil {
		return err
	}
	sh.Append("Студентов", o.Students)
	sh.Append("Бесед", o.Sessions)
	sh.Append("Сообщений", o.Messages)
	sh.Append("Активных планов", o.Trajectories["active"])
	sh.Append("Шагов в планах", o.StepsTotal)
	sh.Append("Шагов пройдено", o.StepsDone)
	sh.Append("Средняя заполненность профиля", o.AvgProfileComplete)
	sh.Append("Открытых сигналов безопасности", o.OpenSafetyFlags)
	sh.Append("Воронка: зарегистрировались", f.Registered)
	sh.Append("Воронка: заполнили профиль наполовину", f.ProfileHalfFilled)
	sh.Append("Воронка: начали диалог", f.StartedDialog)
	sh.Append("Воронка: получили траектории", f.GotTrajectories)
	sh.Append("Воронка: приняли план", f.AcceptedPlan)
	sh.Append("Воронка: прошли шаг", f.CompletedStep)
	return nil
}

func (s *Service) reportStudents(ctx context.Context, sh *xlsx.Sheet) error {
	const maxRows = 50000
	rows, err := s.store.StudentReport(ctx, maxRows+1)
	if err != nil {
		return err
	}
	truncated := len(rows) > maxRows
	if truncated {
		rows = rows[:maxRows]
		defer sh.Append(fmt.Sprintf("… выгружены первые %d студентов (самые новые); остальные — через API /admin/students", maxRows))
	}
	for _, r := range rows {
		var course any
		if r.CourseYear > 0 {
			course = r.CourseYear
		}
		sh.Append(r.Name, r.Email, r.RegisteredAt, r.University, r.City, course, round2(r.Completeness), r.ActiveRole,
			r.StepsDone, r.StepsTotal, r.LastActivity, outcomeRu[r.BestOutcome], r.Applications, r.OpenTasks)
	}
	return nil
}

func (s *Service) reportRisks(ctx context.Context, sh *xlsx.Sheet) error {
	rep, err := s.RiskReport(ctx, "", true)
	if err != nil {
		return err
	}
	for _, r := range rep.Students {
		reasons := make([]string, len(r.Signals))
		for i, sg := range r.Signals {
			reasons[i] = sg.Title
		}
		var acked, note any
		if r.Ack != nil {
			acked, note = r.Ack.At, r.Ack.Note
		}
		sh.Append(r.Name, r.Email, riskRu[r.Level], r.DaysIdle, strings.Join(reasons, "; "), r.Suggestion, acked, note)
	}
	return nil
}

func (s *Service) reportOutcomes(ctx context.Context, sh *xlsx.Sheet) error {
	a, err := s.OutcomeAnalytics(ctx)
	if err != nil {
		return err
	}
	for _, r := range a.ByRole {
		sh.Append(r.RoleTitle, r.Accepted, r.WithOutcome, r.Conversion, r.SameRole, r.MedianDays)
	}
	return nil
}

func (s *Service) reportApplications(ctx context.Context, sh *xlsx.Sheet) error {
	a, err := s.ApplicationAnalytics(ctx)
	if err != nil {
		return err
	}
	for _, c := range a.Companies {
		sh.Append(c.Company, c.Applications, c.Interviews, c.Offers)
	}
	sh.Append("Всего", a.Applied, a.Interview, a.Offer)
	return nil
}

func (s *Service) reportCohorts(ctx context.Context, sh *xlsx.Sheet) error {
	rep, err := s.CohortAnalytics(ctx, 26)
	if err != nil {
		return err
	}
	for _, c := range rep.Cohorts {
		ret := map[int]any{}
		for _, p := range c.Retention {
			if !p.Partial {
				ret[p.Week] = p.Rate
			}
		}
		step := map[string]any{}
		for _, f := range c.Funnel {
			step[f.Step] = f.Count
		}
		sh.Append(c.Week, c.Size, ret[1], ret[2], ret[4], ret[8], step["accepted_plan"], step["outcome"])
	}
	return nil
}

func (s *Service) reportGaps(ctx context.Context, sh *xlsx.Sheet) error {
	gaps, err := s.SkillGaps(ctx)
	if err != nil {
		return err
	}
	for _, g := range gaps {
		name := g.Name
		if name == "" {
			name = g.Skill
		}
		sh.Append(name, g.Students, round2(g.AvgGap))
	}
	return nil
}

func (s *Service) reportDemand(ctx context.Context, sh *xlsx.Sheet) error {
	items, err := s.CatalogDemand(ctx)
	if err != nil {
		return err
	}
	kinds := map[string]string{"course": "курс", "event": "мероприятие", "vacancy": "вакансия"}
	for _, it := range items {
		var share any
		if it.Planned > 0 {
			share = round2(float64(it.Completed) / float64(it.Planned))
		}
		k := kinds[it.Kind]
		if k == "" {
			k = it.Kind
		}
		sh.Append(k, it.Title, it.Planned, it.Completed, share)
	}
	return nil
}
