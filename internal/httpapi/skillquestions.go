package httpapi

import (
	"net/http"

	"github.com/pulse/career-assistant/internal/service"
)

func (s *Server) listSkillQuestions(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ListSkillQuestions(r.Context(), r.URL.Query().Get("status"), r.URL.Query().Get("skill"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) createSkillQuestion(w http.ResponseWriter, r *http.Request) {
	var in service.SkillQuestionInput
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.CreateSkillQuestion(r.Context(), claimsFrom(r).UserID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) updateSkillQuestion(w http.ResponseWriter, r *http.Request) {
	var in service.SkillQuestionInput
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.UpdateSkillQuestion(r.Context(), r.PathValue("id"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) reviewSkillQuestion(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.ReviewSkillQuestion(r.Context(), claimsFrom(r).UserID, r.PathValue("id"), in.Decision, in.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) generateSkillQuestions(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Skill string `json:"skill"`
		Tier  int    `json:"tier"`
		Count int    `json:"count"`
	}
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.GenerateSkillQuestions(r.Context(), claimsFrom(r).UserID, in.Skill, in.Tier, in.Count)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, map[string]any{"items": res})
}
