package httpapi

import (
	"net/http"

	"github.com/pulse/career-assistant/internal/service"
)

// POST /api/v1/sessions/{id}/quiz — начать мини-тест soft skills в беседе.
func (s *Server) startQuiz(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.StartQuiz(r.Context(), claimsFrom(r).UserID, r.PathValue("id"), service.NopEmitter{})
	reply(w, res, err)
}

// POST /api/v1/sessions/{id}/quiz/answer {"option":"B"} — ответ кнопкой.
func (s *Server) answerQuiz(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Option string `json:"option"`
	}
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.AnswerQuiz(r.Context(), claimsFrom(r).UserID, r.PathValue("id"), in.Option, service.NopEmitter{})
	reply(w, res, err)
}

// DELETE /api/v1/sessions/{id}/quiz — прервать тест.
func (s *Server) cancelQuiz(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.CancelQuiz(r.Context(), claimsFrom(r).UserID, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GET /api/v1/profile/soft-skills — последний результат мини-теста с интерпретацией.
func (s *Server) softSkills(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.SoftSkillsResult(r.Context(), claimsFrom(r).UserID)
	reply(w, res, err)
}
