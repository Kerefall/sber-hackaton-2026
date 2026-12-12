package httpapi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/service"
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
