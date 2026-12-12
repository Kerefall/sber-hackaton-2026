package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/service"
)

func qInt(r *http.Request, key string, def int) int {
	if v, err := strconv.Atoi(r.URL.Query().Get(key)); err == nil && v > 0 {
		return v
	}
	return def
}

// ---------- auth ----------

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		FullName string `json:"full_name"`
	}
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.Register(r.Context(), in.Email, in.Password, in.FullName)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.Login(r.Context(), in.Email, in.Password)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	u, err := s.svc.Me(r.Context(), claimsFrom(r).UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, u)
}

// ---------- профиль ----------

func (s *Server) getProfile(w http.ResponseWriter, r *http.Request) {
	p, err := s.svc.GetProfile(r.Context(), claimsFrom(r).UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, p)
}

func (s *Server) patchProfile(w http.ResponseWriter, r *http.Request) {
	var patch service.ProfilePatch
	if err := decode(r, &patch); err != nil {
		writeError(w, err)
		return
	}
	p, err := s.svc.UpdateProfile(r.Context(), claimsFrom(r).UserID, patch)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, p)
}

func (s *Server) listAssessments(w http.ResponseWriter, r *http.Request) {
	as, err := s.svc.ListAssessments(r.Context(), claimsFrom(r).UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, nonNil(as))
}

func (s *Server) addOwnAssessment(w http.ResponseWriter, r *http.Request) {
	var in service.AssessmentInput
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	// Студент добавляет только собственную самооценку: источник и внешний ID задаём сами,
	// иначе можно выдать её за результат внешнего теста или мини-теста.
	in.UserID, in.Email, in.Source, in.ExternalID = claimsFrom(r).UserID, "", service.SelfReportedSource, ""
	res, err := s.svc.AddAssessment(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) integrationAssessment(w http.ResponseWriter, r *http.Request) {
	var in service.AssessmentInput
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.AddAssessment(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) matches(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.RoleMatches(r.Context(), claimsFrom(r).UserID, qInt(r, "limit", 10))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) radar(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.SkillRadar(r.Context(), claimsFrom(r).UserID, r.PathValue("roleID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

// ---------- каталог ----------

func filterFrom(r *http.Request) service.CatalogFilter {
	q := r.URL.Query()
	return service.CatalogFilter{Query: q.Get("q"), Area: q.Get("area"), Skill: q.Get("skill"), RoleID: q.Get("role_id"),
		Format: q.Get("format"), Limit: qInt(r, "limit", 0)}
}

func (s *Server) listSkills(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ListSkills(r.Context())
	respond(w, res, err)
}

func (s *Server) listRoles(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ListRoles(r.Context(), filterFrom(r))
	respond(w, res, err)
}

func (s *Server) roleDetails(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.RoleDetails(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) listCourses(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ListCourses(r.Context(), filterFrom(r))
	respond(w, res, err)
}

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ListEvents(r.Context(), filterFrom(r))
	respond(w, res, err)
}

func (s *Server) listVacancies(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ListVacancies(r.Context(), filterFrom(r))
	respond(w, res, err)
}

func respond[T any](w http.ResponseWriter, list []T, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, nonNil(list))
}

func nonNil[T any](xs []T) []T {
	if xs == nil {
		return []T{}
	}
	return xs
}

// ---------- диалог ----------

func (s *Server) createSession(w http.ResponseWriter, r *http.Request) {
	var in service.CreateSessionInput
	if r.ContentLength != 0 {
		if err := decode(r, &in); err != nil {
			writeError(w, err)
			return
		}
	}
	res, err := s.svc.CreateSession(r.Context(), claimsFrom(r).UserID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ListSessions(r.Context(), claimsFrom(r).UserID)
	respond(w, res, err)
}

func (s *Server) getSession(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r)
	res, err := s.svc.GetSession(r.Context(), c.UserID, c.Role, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeleteSession(r.Context(), claimsFrom(r).UserID, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) closeSession(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.CloseSession(r.Context(), claimsFrom(r).UserID, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "closed"})
}

type messageIn struct {
	Text string `json:"text"`
}

func (s *Server) sendMessage(w http.ResponseWriter, r *http.Request) {
	var in messageIn
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.SendMessage(r.Context(), claimsFrom(r).UserID, r.PathValue("id"), in.Text, service.NopEmitter{})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

// ---------- SSE ----------

type sseEmitter struct {
	w http.ResponseWriter
	f http.Flusher
}

func (e *sseEmitter) send(event string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(e.w, "event: %s\ndata: %s\n\n", event, b); err != nil {
		return err
	}
	e.f.Flush()
	return nil
}

func (e *sseEmitter) Delta(text string) error {
	return e.send("delta", map[string]string{"text": text})
}
func (e *sseEmitter) Event(name string, data any) { _ = e.send(name, data) }

// streamMessage — ответ ассистента токен за токеном (text/event-stream).
// События: user_message, delta, reset, assistant_message, profile_update, state, done | error.
func (s *Server) streamMessage(w http.ResponseWriter, r *http.Request) {
	var in messageIn
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	f, ok := w.(http.Flusher)
	if !ok {
		writeError(w, fmt.Errorf("streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	em := &sseEmitter{w: w, f: f}
	_ = em.send("ping", map[string]int64{"ts": time.Now().Unix()})

	res, err := s.svc.SendMessage(r.Context(), claimsFrom(r).UserID, r.PathValue("id"), in.Text, em)
	if err != nil {
		_ = em.send("error", map[string]string{"error": errText(err)})
		return
	}
	_ = em.send("done", res)
}

func errText(err error) string {
	rec := &recorder{header: http.Header{}}
	writeError(rec, err)
	var m map[string]string
	_ = json.Unmarshal(rec.body, &m)
	return m["error"]
}

type recorder struct {
	header http.Header
	body   []byte
}

func (r *recorder) Header() http.Header         { return r.header }
func (r *recorder) Write(b []byte) (int, error) { r.body = append(r.body, b...); return len(b), nil }
func (r *recorder) WriteHeader(int)             {}

// ---------- траектории ----------

func (s *Server) generate(w http.ResponseWriter, r *http.Request) {
	var in service.GenerateInput
	if r.ContentLength != 0 {
		if err := decode(r, &in); err != nil {
			writeError(w, err)
			return
		}
	}
	res, err := s.svc.GenerateTrajectories(r.Context(), claimsFrom(r).UserID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) listTrajectories(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ListTrajectories(r.Context(), claimsFrom(r).UserID, r.URL.Query().Get("status"))
	respond(w, res, err)
}

func (s *Server) getTrajectory(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r)
	res, err := s.svc.GetTrajectory(r.Context(), c.UserID, c.Role, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

type statusIn struct {
	Status string `json:"status"`
}

func (s *Server) patchTrajectory(w http.ResponseWriter, r *http.Request) {
	var in statusIn
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.SetTrajectoryStatus(r.Context(), claimsFrom(r).UserID, r.PathValue("id"), in.Status)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) patchStep(w http.ResponseWriter, r *http.Request) {
	var in statusIn
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.SetStepStatus(r.Context(), claimsFrom(r).UserID, r.PathValue("id"), in.Status)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) exportMD(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r)
	md, err := s.svc.ExportMarkdown(r.Context(), c.UserID, c.Role, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="trajectory.md"`)
	_, _ = w.Write([]byte(md))
}

func (s *Server) exportICS(w http.ResponseWriter, r *http.Request) {
	c := claimsFrom(r)
	ics, err := s.svc.ExportICS(r.Context(), c.UserID, c.Role, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="trajectory.ics"`)
	_, _ = w.Write([]byte(ics))
}

func (s *Server) feedback(w http.ResponseWriter, r *http.Request) {
	var f domain.Feedback
	if err := decode(r, &f); err != nil {
		writeError(w, err)
		return
	}
	f.UserID = claimsFrom(r).UserID
	effect, err := s.svc.AddFeedback(r.Context(), &f)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, struct {
		domain.Feedback
		Effect string `json:"effect"`
	}{f, effect})
}
