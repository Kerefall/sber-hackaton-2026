package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/service"
	"github.com/pulse/career-assistant/internal/telegram"
)

// decodeOptional — как decode, но пустое тело допустимо (все поля необязательны).
func decodeOptional(r *http.Request, v any) error {
	err := decode(r, v)
	if err != nil && errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func (s *Server) rebuildTrajectory(w http.ResponseWriter, r *http.Request) {
	var in service.RebuildInput
	if err := decodeOptional(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.RebuildTrajectory(r.Context(), claimsFrom(r).UserID, r.PathValue("id"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) eventAvailability(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.EventAvailability(r.Context(), claimsFrom(r).UserID, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) registerForEvent(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.RegisterForEvent(r.Context(), claimsFrom(r).UserID, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	status := 201
	if res.Status == "waitlisted" {
		status = 202
	}
	writeJSON(w, status, res)
}

func (s *Server) cancelEventRegistration(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.CancelEventRegistration(r.Context(), claimsFrom(r).UserID, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) myEvents(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.MyEvents(r.Context(), claimsFrom(r).UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"registrations": res})
}

func (s *Server) eventRegistrations(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.EventRegistrations(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"registrations": res})
}

func (s *Server) markAttendance(w http.ResponseWriter, r *http.Request) {
	var in struct {
		UserID   string `json:"user_id"`
		Attended *bool  `json:"attended"`
	}
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	if in.UserID == "" || in.Attended == nil {
		writeError(w, fmt.Errorf("%w: нужны user_id и attended", domain.ErrValidation))
		return
	}
	res, err := s.svc.MarkAttendance(r.Context(), r.PathValue("id"), in.UserID, *in.Attended)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) notifications(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	unread := q.Get("unread") == "1" || q.Get("unread") == "true"
	res, err := s.svc.Notifications(r.Context(), claimsFrom(r).UserID, unread, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) readNotifications(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if err := decodeOptional(r, &in); err != nil {
		writeError(w, err)
		return
	}
	n, err := s.svc.MarkNotificationsRead(r.Context(), claimsFrom(r).UserID, in.IDs)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]int64{"marked": n})
}

func (s *Server) digest(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.Digest(r.Context(), claimsFrom(r).UserID, time.Now())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) runNotifier(w http.ResponseWriter, r *http.Request) {
	force := r.URL.Query().Get("digest") == "1"
	res, err := s.svc.NotifyTick(r.Context(), time.Now(), force)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) portfolio(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.Portfolio(r.Context(), claimsFrom(r).UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": res})
}

func (s *Server) addPortfolioItem(w http.ResponseWriter, r *http.Request) {
	var in service.PortfolioInput
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.AddPortfolioItem(r.Context(), claimsFrom(r).UserID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) updatePortfolioItem(w http.ResponseWriter, r *http.Request) {
	var in service.PortfolioInput
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.UpdatePortfolioItem(r.Context(), claimsFrom(r).UserID, r.PathValue("id"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) deletePortfolioItem(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeletePortfolioItem(r.Context(), claimsFrom(r).UserID, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(204)
}

// resume — резюме под целевую роль: JSON по умолчанию, Markdown при ?format=md.
func (s *Server) resume(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.BuildResume(r.Context(), claimsFrom(r).UserID, r.URL.Query().Get("role_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if r.URL.Query().Get("format") == "md" {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="resume.md"`)
		_, _ = w.Write([]byte(res.Markdown))
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) importResume(w http.ResponseWriter, r *http.Request) {
	var in service.ResumeImportInput
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.ImportResume(r.Context(), claimsFrom(r).UserID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

// ---------- Подтверждение навыков ----------

func (s *Server) skillChecks(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.SkillChecks(r.Context(), claimsFrom(r).UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"skills": res})
}

func (s *Server) startSkillCheck(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.StartSkillCheck(r.Context(), claimsFrom(r).UserID, r.PathValue("skill"))
	if err != nil {
		writeError(w, err)
		return
	}
	status := 201
	if res.Resumed {
		status = 200
	}
	writeJSON(w, status, res)
}

func (s *Server) submitSkillCheck(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Answers map[string]string `json:"answers"` // id задачи → буква варианта A–D
	}
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.SubmitSkillCheck(r.Context(), claimsFrom(r).UserID, r.PathValue("id"), in.Answers)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

// ---------- Telegram ----------

func (s *Server) telegramStatus(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.TelegramStatus(r.Context(), claimsFrom(r).UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) telegramLink(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.TelegramLinkCode(r.Context(), claimsFrom(r).UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) telegramSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kinds []string `json:"kinds"`
	}
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.SetTelegramKinds(r.Context(), claimsFrom(r).UserID, in.Kinds)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) telegramUnlink(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.UnlinkTelegram(r.Context(), claimsFrom(r).UserID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(204)
}

// telegramWebhook принимает обновления бота. Подлинность — по секрету в заголовке, который
// Telegram присылает с каждым запросом (задаётся при setWebhook).
func (s *Server) telegramWebhook(w http.ResponseWriter, r *http.Request) {
	secret := s.cfg.Telegram.WebhookSecret
	got := r.Header.Get("X-Telegram-Bot-Api-Secret-Token")
	if secret == "" || subtle.ConstantTimeCompare([]byte(got), []byte(secret)) != 1 {
		http.NotFound(w, r)
		return
	}
	var up telegram.Update
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&up); err != nil {
		w.WriteHeader(200) // некорректное обновление повторять бессмысленно
		return
	}
	s.svc.HandleTelegramUpdate(r.Context(), up)
	w.WriteHeader(200)
}

// ---------- календарь ----------

func writeICS(w http.ResponseWriter, data []byte, filename string) {
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	if filename != "" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	}
	w.Header().Set("Cache-Control", "private, max-age=300")
	_, _ = w.Write(data)
}

func (s *Server) eventICS(w http.ResponseWriter, r *http.Request) {
	data, name, err := s.svc.EventICS(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeICS(w, data, name)
}

func (s *Server) myCalendarICS(w http.ResponseWriter, r *http.Request) {
	data, err := s.svc.MyCalendarICS(r.Context(), claimsFrom(r).UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeICS(w, data, "pulse-events.ics")
}

// publicBaseURL — адрес сервиса для ссылок наружу: PUBLIC_URL или адрес текущего запроса.
func (s *Server) publicBaseURL(r *http.Request) string {
	if s.cfg.PublicURL != "" {
		return s.cfg.PublicURL
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (s *Server) calendarFeedStatus(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.CalendarFeedStatus(r.Context(), claimsFrom(r).UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) createCalendarFeed(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.CreateCalendarFeed(r.Context(), claimsFrom(r).UserID, s.publicBaseURL(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) deleteCalendarFeed(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeleteCalendarFeed(r.Context(), claimsFrom(r).UserID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(204)
}

// calendarFeed отдаёт календарь по секретной ссылке — без входа, его читает приложение календаря.
func (s *Server) calendarFeed(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutSuffix(r.PathValue("file"), ".ics")
	if !ok {
		http.NotFound(w, r)
		return
	}
	data, err := s.svc.CalendarByToken(r.Context(), token)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		writeError(w, err)
		return
	}
	writeICS(w, data, "")
}

// ---------- мои данные ----------

func (s *Server) exportMyData(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ExportMyData(r.Context(), claimsFrom(r).UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="pulse-my-data.json"`)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, res)
}

func (s *Server) deleteMyAccount(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	if err := s.svc.DeleteMyAccount(r.Context(), claimsFrom(r).UserID, in.Password); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(204)
}

// ---------- тренажёр собеседования ----------

func (s *Server) startInterview(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RoleID string `json:"role_id"`
	}
	if r.ContentLength != 0 {
		if err := decode(r, &in); err != nil {
			writeError(w, err)
			return
		}
	}
	res, err := s.svc.StartInterview(r.Context(), claimsFrom(r).UserID, in.RoleID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) listInterviews(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ListInterviews(r.Context(), claimsFrom(r).UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"interviews": res})
}

func (s *Server) getInterview(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.GetInterview(r.Context(), claimsFrom(r).UserID, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) answerInterview(w http.ResponseWriter, r *http.Request) {
	var in struct {
		N    int    `json:"n"`
		Text string `json:"text"`
	}
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.AnswerInterview(r.Context(), claimsFrom(r).UserID, r.PathValue("id"), in.N, in.Text)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}
