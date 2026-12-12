// Package httpapi — REST API + SSE поверх сервисного слоя.
package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/config"
	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/metrics"
	"github.com/pulse/career-assistant/internal/service"
)

//go:embed openapi.yaml
var openapiSpec []byte

type Server struct {
	svc *service.Service
	cfg config.Config
	log *slog.Logger
}

func New(svc *service.Service, cfg config.Config, log *slog.Logger) *Server {
	return &Server{svc: svc, cfg: cfg, log: log}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// --- служебное ---
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /readyz", s.ready)
	mux.HandleFunc("GET /api/v1/openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write(openapiSpec)
	})
	mux.HandleFunc("GET /docs", s.docs)
	mux.HandleFunc("GET /metrics", s.metrics)

	// --- авторизация ---
	mux.HandleFunc("POST /api/v1/auth/register", s.register)
	mux.HandleFunc("POST /api/v1/auth/login", s.login)

	auth := func(h http.HandlerFunc) http.Handler { return s.requireAuth(h) }
	staff := func(h http.HandlerFunc) http.Handler {
		return s.requireAuth(s.requireRole(h, domain.RoleCurator, domain.RoleAdmin))
	}
	admin := func(h http.HandlerFunc) http.Handler { return s.requireAuth(s.requireRole(h, domain.RoleAdmin)) }
	// content — каталог, задачи навыков и обезличенная аналитика: методист, куратор, админ.
	// Персональные данные студентов (карточки, риски, заметки, рассылки, выгрузки) методисту недоступны.
	content := func(h http.HandlerFunc) http.Handler {
		return s.requireAuth(s.requireRole(h, domain.RoleMethodist, domain.RoleCurator, domain.RoleAdmin))
	}
	integration := func(h http.HandlerFunc) http.Handler { return s.requireAPIKey(h) }

	mux.Handle("GET /api/v1/me", auth(s.me))

	// --- профиль студента ---
	mux.Handle("GET /api/v1/profile", auth(s.getProfile))
	mux.Handle("PATCH /api/v1/profile", auth(s.patchProfile))
	mux.Handle("GET /api/v1/profile/assessments", auth(s.listAssessments))
	mux.Handle("POST /api/v1/profile/assessments", auth(s.addOwnAssessment))
	mux.Handle("GET /api/v1/profile/matches", auth(s.matches))
	mux.Handle("GET /api/v1/profile/soft-skills", auth(s.softSkills))
	mux.Handle("GET /api/v1/profile/radar/{roleID}", auth(s.radar))
	mux.Handle("GET /api/v1/profile/compare", auth(s.compareRoles))
	mux.Handle("POST /api/v1/profile/vacancy-analysis", auth(s.analyzeVacancy))
	mux.Handle("POST /api/v1/profile/resume-import", auth(s.importResume))

	// --- каталог (чтение) ---
	mux.Handle("GET /api/v1/catalog/skills", auth(s.listSkills))
	mux.Handle("GET /api/v1/catalog/roles", auth(s.listRoles))
	mux.Handle("GET /api/v1/catalog/roles/{id}", auth(s.roleDetails))
	mux.Handle("GET /api/v1/catalog/courses", auth(s.listCourses))
	mux.Handle("GET /api/v1/catalog/events", auth(s.listEvents))
	mux.Handle("GET /api/v1/catalog/vacancies", auth(s.listVacancies))
	mux.Handle("GET /api/v1/catalog/search", auth(s.searchCatalog))
	mux.Handle("GET /api/v1/catalog/{kind}/{id}/similar", auth(s.similarItems))

	// --- мероприятия: запись и лист ожидания ---
	mux.Handle("GET /api/v1/events/{id}", auth(s.eventAvailability))
	mux.Handle("POST /api/v1/events/{id}/registration", auth(s.registerForEvent))
	mux.Handle("DELETE /api/v1/events/{id}/registration", auth(s.cancelEventRegistration))
	mux.Handle("GET /api/v1/me/events", auth(s.myEvents))
	mux.Handle("GET /api/v1/me/ability", auth(s.myAbility))
	mux.Handle("GET /api/v1/me/competencies", auth(s.myCompetencies))
	mux.Handle("GET /api/v1/competencies", auth(s.competencyModel))
	mux.Handle("GET /api/v1/events/{id}/calendar.ics", auth(s.eventICS))
	mux.Handle("GET /api/v1/me/calendar.ics", auth(s.myCalendarICS))
	mux.Handle("GET /api/v1/me/calendar/feed", auth(s.calendarFeedStatus))
	mux.Handle("POST /api/v1/me/calendar/feed", auth(s.createCalendarFeed))
	mux.Handle("DELETE /api/v1/me/calendar/feed", auth(s.deleteCalendarFeed))
	mux.HandleFunc("GET /api/v1/calendar/{file}", s.calendarFeed)

	// --- уведомления и дайджест ---
	mux.Handle("GET /api/v1/notifications", auth(s.notifications))
	mux.Handle("POST /api/v1/notifications/read", auth(s.readNotifications))
	mux.Handle("GET /api/v1/me/digest", auth(s.digest))

	// --- портфолио и резюме ---
	mux.Handle("POST /api/v1/interviews", auth(s.startInterview))
	mux.Handle("GET /api/v1/interviews", auth(s.listInterviews))
	mux.Handle("GET /api/v1/interviews/{id}", auth(s.getInterview))
	mux.Handle("POST /api/v1/interviews/{id}/answers", auth(s.answerInterview))
	mux.Handle("GET /api/v1/me/export", auth(s.exportMyData))
	mux.Handle("DELETE /api/v1/me", auth(s.deleteMyAccount))
	mux.Handle("GET /api/v1/me/telegram", auth(s.telegramStatus))
	mux.Handle("POST /api/v1/me/telegram/link", auth(s.telegramLink))
	mux.Handle("PATCH /api/v1/me/telegram", auth(s.telegramSettings))
	mux.Handle("DELETE /api/v1/me/telegram", auth(s.telegramUnlink))
	mux.HandleFunc("POST /api/v1/integrations/telegram/webhook", s.telegramWebhook)
	mux.Handle("GET /api/v1/skill-checks", auth(s.skillChecks))
	mux.Handle("POST /api/v1/skill-checks/{skill}/start", auth(s.startSkillCheck))
	mux.Handle("POST /api/v1/skill-checks/attempts/{id}/submit", auth(s.submitSkillCheck))
	mux.Handle("GET /api/v1/portfolio", auth(s.portfolio))
	mux.Handle("POST /api/v1/portfolio", auth(s.addPortfolioItem))
	mux.Handle("PATCH /api/v1/portfolio/{id}", auth(s.updatePortfolioItem))
	mux.Handle("DELETE /api/v1/portfolio/{id}", auth(s.deletePortfolioItem))
	mux.Handle("GET /api/v1/resume", auth(s.resume))
	mux.Handle("GET /api/v1/outcomes", auth(s.listOutcomes))
	mux.Handle("GET /api/v1/explain/{kind}/{id}", auth(s.explain))
	mux.Handle("POST /api/v1/outcomes", auth(s.addOutcome))
	mux.Handle("DELETE /api/v1/outcomes/{id}", auth(s.deleteOutcome))
	mux.Handle("GET /api/v1/applications", auth(s.listApplications))
	mux.Handle("POST /api/v1/applications", auth(s.addApplication))
	mux.Handle("PATCH /api/v1/applications/{id}", auth(s.updateApplication))
	mux.Handle("DELETE /api/v1/applications/{id}", auth(s.deleteApplication))

	// --- диалог ---
	mux.Handle("POST /api/v1/sessions", auth(s.createSession))
	mux.Handle("GET /api/v1/sessions", auth(s.listSessions))
	mux.Handle("GET /api/v1/sessions/{id}", auth(s.getSession))
	mux.Handle("DELETE /api/v1/sessions/{id}", auth(s.deleteSession))
	mux.Handle("POST /api/v1/sessions/{id}/close", auth(s.closeSession))
	mux.Handle("POST /api/v1/sessions/{id}/messages", auth(s.sendMessage))
	mux.Handle("POST /api/v1/sessions/{id}/messages/stream", auth(s.streamMessage))
	mux.Handle("POST /api/v1/sessions/{id}/quiz", auth(s.startQuiz))
	mux.Handle("POST /api/v1/sessions/{id}/quiz/answer", auth(s.answerQuiz))
	mux.Handle("DELETE /api/v1/sessions/{id}/quiz", auth(s.cancelQuiz))

	// --- траектории ---
	mux.Handle("POST /api/v1/trajectories/generate", auth(s.generate))
	mux.Handle("GET /api/v1/trajectories", auth(s.listTrajectories))
	mux.Handle("GET /api/v1/trajectories/{id}", auth(s.getTrajectory))
	mux.Handle("PATCH /api/v1/trajectories/{id}", auth(s.patchTrajectory))
	mux.Handle("POST /api/v1/trajectories/{id}/rebuild", auth(s.rebuildTrajectory))
	mux.Handle("GET /api/v1/trajectories/{id}/stale", auth(s.staleSteps))
	mux.Handle("POST /api/v1/trajectories/{id}/refresh", auth(s.refreshTrajectory))
	mux.Handle("GET /api/v1/trajectories/{id}/export.md", auth(s.exportMD))
	mux.Handle("GET /api/v1/trajectories/{id}/export.ics", auth(s.exportICS))
	mux.Handle("PATCH /api/v1/steps/{id}", auth(s.patchStep))
	mux.Handle("POST /api/v1/feedback", auth(s.feedback))

	// --- кабинет куратора / администратора ---
	mux.Handle("GET /api/v1/admin/catalog/freshness", content(s.catalogFreshness))
	mux.Handle("GET /api/v1/admin/skill-questions", content(s.listSkillQuestions))
	mux.Handle("POST /api/v1/admin/skill-questions", content(s.createSkillQuestion))
	mux.Handle("POST /api/v1/admin/skill-questions/generate", content(s.generateSkillQuestions))
	mux.Handle("PATCH /api/v1/admin/skill-questions/{id}", content(s.updateSkillQuestion))
	mux.Handle("POST /api/v1/admin/skill-questions/{id}/review", content(s.reviewSkillQuestion))
	mux.Handle("POST /api/v1/admin/catalog/{kind}", content(s.upsertCatalog))
	mux.Handle("PUT /api/v1/admin/catalog/{kind}/{id}", content(s.upsertCatalog))
	mux.Handle("DELETE /api/v1/admin/catalog/{kind}/{id}", content(s.deleteCatalog))
	mux.Handle("POST /api/v1/admin/import", content(s.importCatalog))
	mux.Handle("POST /api/v1/admin/import/csv", content(s.importCSV))
	// результаты тестов способностей — данные студентов: только куратор и админ
	mux.Handle("POST /api/v1/admin/ability-tests/import", staff(s.importAbility))
	mux.Handle("PUT /api/v1/admin/students/{id}/person-id", staff(s.linkPersonID))
	mux.Handle("GET /api/v1/admin/import/csv/template", content(s.csvTemplate))
	mux.Handle("GET /api/v1/admin/semantic/status", content(s.semanticStatus))
	mux.Handle("POST /api/v1/admin/semantic/reindex", admin(s.semanticReindex))
	mux.Handle("GET /api/v1/admin/analytics/overview", staff(s.analyticsOverview))
	mux.Handle("GET /api/v1/admin/analytics/roles", content(s.analyticsRoles))
	mux.Handle("GET /api/v1/admin/analytics/skill-gaps", content(s.analyticsGaps))
	mux.Handle("GET /api/v1/admin/analytics/demand", content(s.analyticsDemand))
	mux.Handle("GET /api/v1/admin/analytics/funnel", staff(s.analyticsFunnel))
	mux.Handle("GET /api/v1/admin/analytics/coverage", content(s.analyticsCoverage))
	mux.Handle("GET /api/v1/admin/analytics/ratings", content(s.analyticsRatings))
	mux.Handle("GET /api/v1/admin/analytics/outcomes", staff(s.analyticsOutcomes))
	mux.Handle("GET /api/v1/admin/analytics/cohorts", staff(s.analyticsCohorts))
	mux.Handle("GET /api/v1/admin/analytics/applications", staff(s.analyticsApplications))
	mux.Handle("GET /api/v1/admin/analytics/llm-usage", staff(s.analyticsLLM))
	mux.Handle("GET /api/v1/admin/safety-flags", staff(s.safetyFlags))
	mux.Handle("POST /api/v1/admin/safety-flags/{id}/resolve", staff(s.resolveFlag))
	mux.Handle("GET /api/v1/admin/students", staff(s.listStudents))
	mux.Handle("GET /api/v1/admin/students/{id}", staff(s.studentCard))
	mux.Handle("GET /api/v1/admin/students/{id}/notes", staff(s.staffNotes))
	mux.Handle("POST /api/v1/admin/students/{id}/notes", staff(s.addStaffNote))
	mux.Handle("PATCH /api/v1/admin/notes/{id}", staff(s.updateStaffNote))
	mux.Handle("DELETE /api/v1/admin/notes/{id}", staff(s.deleteStaffNote))
	mux.Handle("GET /api/v1/admin/tasks", staff(s.staffTasks))
	mux.Handle("POST /api/v1/admin/broadcasts/preview", staff(s.previewBroadcast))
	mux.Handle("POST /api/v1/admin/broadcasts", staff(s.sendBroadcast))
	mux.Handle("GET /api/v1/admin/broadcasts", staff(s.listBroadcasts))
	mux.Handle("GET /api/v1/admin/reports", staff(s.reportSheets))
	mux.Handle("GET /api/v1/admin/reports/export.xlsx", staff(s.exportReport))
	mux.Handle("GET /api/v1/admin/risks", staff(s.riskReport))
	mux.Handle("POST /api/v1/admin/risks/{id}/ack", staff(s.ackRisk))
	mux.Handle("GET /api/v1/admin/students/{id}/compare", staff(s.compareRolesForStudent))
	mux.Handle("POST /api/v1/admin/users", admin(s.createUser))
	mux.Handle("GET /api/v1/admin/events/{id}/registrations", staff(s.eventRegistrations))
	mux.Handle("POST /api/v1/admin/events/{id}/attendance", staff(s.markAttendance))
	mux.Handle("POST /api/v1/admin/notifications/run", admin(s.runNotifier))
	mux.Handle("GET /api/v1/admin/experiments", staff(s.listExperiments))
	mux.Handle("POST /api/v1/admin/experiments", admin(s.createExperiment))
	mux.Handle("POST /api/v1/admin/experiments/{id}/start", admin(s.startExperiment))
	mux.Handle("POST /api/v1/admin/experiments/{id}/stop", admin(s.stopExperiment))
	mux.Handle("GET /api/v1/admin/experiments/{id}/results", staff(s.experimentResults))

	// --- интеграции внешних систем (X-API-Key) ---
	mux.Handle("POST /api/v1/integrations/assessments", integration(s.integrationAssessment))
	mux.Handle("POST /api/v1/integrations/catalog", integration(s.importCatalog))
	mux.Handle("POST /api/v1/integrations/ability-results", integration(s.integrationAbility))

	return s.recoverer(s.requestLog(s.cors(mux)))
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.svc.Ping(ctx); err != nil {
		writeJSON(w, 503, map[string]string{"status": "db unavailable"})
		return
	}
	writeJSON(w, 200, map[string]string{"status": "ready", "llm": s.svc.LLMName()})
}

// metrics отдаёт метрики в формате Prometheus. Если задан METRICS_TOKEN, нужен заголовок
// Authorization: Bearer <token> — так метрики можно не прятать за отдельный порт.
func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	if s.cfg.MetricsToken != "" {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.cfg.MetricsToken)) != 1 {
			writeError(w, domain.ErrUnauthorized)
			return
		}
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = metrics.Default.WriteTo(w)
}

func (s *Server) docs(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<!doctype html><html><head><meta charset="utf-8"><title>Pulse Career API</title>
<link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css"></head><body><div id="ui"></div>
<script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
<script>SwaggerUIBundle({url:'/api/v1/openapi.yaml',dom_id:'#ui'})</script></body></html>`))
}

// ---------- middleware ----------

type ctxKey int

const (
	ctxClaims ctxKey = iota
	ctxReqID
)

func claimsFrom(r *http.Request) *service.Claims {
	c, _ := r.Context().Value(ctxClaims).(*service.Claims)
	return c
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		tok, ok := strings.CutPrefix(h, "Bearer ")
		if !ok || tok == "" {
			writeError(w, domain.ErrUnauthorized)
			return
		}
		c, err := s.svc.ParseToken(tok)
		if err != nil {
			writeError(w, err)
			return
		}
		if err := s.svc.UserActive(r.Context(), c.UserID); err != nil {
			writeError(w, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxClaims, c)))
	})
}

func (s *Server) requireRole(next http.Handler, roles ...domain.UserRole) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := claimsFrom(r)
		for _, role := range roles {
			if c != nil && c.Role == role {
				next.ServeHTTP(w, r)
				return
			}
		}
		writeError(w, domain.ErrForbidden)
	})
}

func (s *Server) requireAPIKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("X-API-Key")
		if key == "" || subtle.ConstantTimeCompare([]byte(key), []byte(s.cfg.IntegrationKey)) != 1 {
			writeError(w, domain.ErrUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) cors(next http.Handler) http.Handler {
	allowAll := len(s.cfg.CORSOrigins) == 1 && s.cfg.CORSOrigins[0] == "*"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			allowed := allowAll
			for _, o := range s.cfg.CORSOrigins {
				allowed = allowed || strings.TrimSpace(o) == origin
			}
			if allowed {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-API-Key")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// Flush нужен для SSE через обёртку.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		id := r.Header.Get("X-Request-ID")
		if id == "" {
			b := make([]byte, 8)
			_, _ = rand.Read(b)
			id = hex.EncodeToString(b)
		}
		w.Header().Set("X-Request-ID", id)
		sw := &statusWriter{ResponseWriter: w, status: 200}
		r2 := r.WithContext(context.WithValue(r.Context(), ctxReqID, id))
		next.ServeHTTP(sw, r2)
		// ServeMux записывает в запрос шаблон маршрута — метка с малой кардинальностью
		route := r2.Pattern
		if route == "" {
			route = "unmatched"
		}
		if route != "GET /metrics" {
			metrics.HTTPRequests.Inc(route, strconv.Itoa(sw.status))
			metrics.HTTPDuration.Since(start, route)
		}
		s.log.Info("http", "method", r.Method, "path", logPath(r.URL.Path), "status", sw.status, "dur_ms", time.Since(start).Milliseconds(), "req_id", id)
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic", "err", rec, "stack", string(debug.Stack()))
				writeJSON(w, 500, map[string]string{"error": "internal error"})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// ---------- ответы ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	status := 500
	msg := "internal error"
	switch {
	case errors.Is(err, domain.ErrNotFound):
		status, msg = 404, "not found"
	case errors.Is(err, domain.ErrUnauthorized):
		status, msg = 401, "unauthorized"
	case errors.Is(err, domain.ErrForbidden):
		status, msg = 403, "forbidden"
	case errors.Is(err, domain.ErrValidation):
		status, msg = 400, err.Error()
	case errors.Is(err, domain.ErrConflict):
		status, msg = 409, err.Error()
	case errors.Is(err, context.Canceled):
		// клиент закрыл соединение, не дождавшись ответа: это не сбой сервера (код 499, как у nginx)
		status, msg = 499, "client closed request"
	case errors.Is(err, domain.ErrRateLimited):
		status, msg = 429, "слишком много запросов — попробуйте через пару минут"
		if s := err.Error(); s != domain.ErrRateLimited.Error() {
			msg = strings.TrimPrefix(s, domain.ErrRateLimited.Error()+": ") // своё пояснение (например, лимит попыток проверки)
		}
	}
	if status == 500 {
		slog.Error("request failed", "err", err)
	}
	writeJSON(w, status, map[string]string{"error": msg})
}

func decode(r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(nil, r.Body, 5<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: некорректный JSON: %w", domain.ErrValidation, err)
	}
	return nil
}

// logPath скрывает секреты, которые передаются в самом адресе (ссылка-подписка на календарь).
func logPath(p string) string {
	if strings.HasPrefix(p, "/api/v1/calendar/") {
		return "/api/v1/calendar/<скрыто>"
	}
	return p
}
