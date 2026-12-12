// Package seed наполняет пустую базу демонстрационным каталогом и тестовыми пользователями.
package seed

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/service"
	"github.com/pulse/career-assistant/internal/storage"
)

//go:embed catalog.json
var catalogJSON []byte

type seedEvent struct {
	domain.Event
	InDays int `json:"in_days"`
	Hour   int `json:"hour"`
}

type seedFile struct {
	Skills    []domain.Skill          `json:"skills"`
	Roles     []domain.JobRole        `json:"roles"`
	Courses   []domain.Course         `json:"courses"`
	Events    []seedEvent             `json:"events"`
	Vacancies []service.ImportVacancy `json:"vacancies"`
}

// Run загружает каталог, если он пуст, и создаёт демо-пользователей, если их нет.
//
// В production демо-пользователь создаётся, только если его пароль явно задан
// (SEED_ADMIN_PASSWORD и т. п.): учётки с паролями из README там недопустимы.
func Run(ctx context.Context, store *storage.Store, svc *service.Service, log *slog.Logger, production bool) error {
	empty, err := store.CatalogEmpty(ctx)
	if err != nil {
		return err
	}
	if empty {
		var f seedFile
		if err := json.Unmarshal(catalogJSON, &f); err != nil {
			return fmt.Errorf("seed json: %w", err)
		}
		payload := service.ImportPayload{Skills: f.Skills, Roles: f.Roles, Vacancies: f.Vacancies}
		for i := range f.Courses {
			f.Courses[i].IsActive = true
		}
		payload.Courses = f.Courses
		day := time.Now().Truncate(24 * time.Hour)
		for _, e := range f.Events {
			ev := e.Event
			ev.StartsAt = day.AddDate(0, 0, e.InDays).Add(time.Duration(e.Hour) * time.Hour)
			ev.URL = "https://pulse.example/events/" + ev.ExternalID
			payload.Events = append(payload.Events, ev)
		}
		for i := range payload.Vacancies {
			payload.Vacancies[i].IsActive = true
		}
		rep, err := svc.Import(ctx, payload)
		if err != nil {
			return err
		}
		log.Info("seed: catalog loaded", "upserted", rep.Created, "errors", rep.Errors, "unknown_skills", rep.UnknownSkills)
	}

	n, err := store.CountUsers(ctx)
	if err != nil || n > 0 {
		return err
	}
	users := []struct {
		email, pass, name string
		role              domain.UserRole
		custom            bool
	}{
		{"admin@pulse.local", env("SEED_ADMIN_PASSWORD", "admin12345"), "Администратор платформы", domain.RoleAdmin, os.Getenv("SEED_ADMIN_PASSWORD") != ""},
		{"curator@pulse.local", env("SEED_CURATOR_PASSWORD", "curator12345"), "Карьерный консультант", domain.RoleCurator, os.Getenv("SEED_CURATOR_PASSWORD") != ""},
		{"student@pulse.local", env("SEED_STUDENT_PASSWORD", "student12345"), "Алина Демо", domain.RoleStudent, os.Getenv("SEED_STUDENT_PASSWORD") != ""},
	}
	var seeded []string
	for _, u := range users {
		if production && !u.custom {
			log.Warn("seed: demo user skipped in production (set its SEED_*_PASSWORD to create it)", "email", u.email)
			continue
		}
		seeded = append(seeded, u.email)
		created, err := svc.CreateStaff(ctx, u.email, u.pass, u.name, u.role)
		if err != nil && !errors.Is(err, domain.ErrConflict) {
			return err
		}
		if created != nil && u.role == domain.RoleStudent {
			if err := seedStudent(ctx, svc, created.ID); err != nil {
				return err
			}
		}
	}
	log.Info("seed: demo users created", "emails", seeded)
	return nil
}

// seedStudent — частично заполненный профиль + результаты теста soft skills «из внешней системы».
func seedStudent(ctx context.Context, svc *service.Service, userID string) error {
	spec, year, hours := "Прикладная информатика", 2, 6
	_, err := svc.UpdateProfile(ctx, userID, service.ProfilePatch{
		Specialty:   &spec,
		CourseYear:  &year,
		WeeklyHours: &hours,
		Skills: &[]domain.SkillLevel{
			{Skill: "Python", Level: 1}, {Skill: "Excel", Level: 2},
		},
	})
	if err != nil {
		return err
	}
	_, err = svc.AddAssessment(ctx, service.AssessmentInput{
		UserID: userID, Source: "pulse-softskills-test", Kind: "soft_skills", ExternalID: "demo-1",
		Scores: map[string]float64{
			"Коммуникация": 72, "Командная работа": 80, "Критическое мышление": 64, "Креативность": 58,
			"Эмпатия": 85, "Лидерство": 40, "Тайм-менеджмент": 45, "Стрессоустойчивость": 55, "Внимательность": 70,
		},
	})
	return err
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
