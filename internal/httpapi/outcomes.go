package httpapi

import (
	"net/http"

	"github.com/pulse/career-assistant/internal/service"
)

func (s *Server) listOutcomes(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ListOutcomes(r.Context(), claimsFrom(r).UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"outcomes": res})
}

func (s *Server) addOutcome(w http.ResponseWriter, r *http.Request) {
	var in service.OutcomeInput
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.AddOutcome(r.Context(), claimsFrom(r).UserID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) deleteOutcome(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeleteOutcome(r.Context(), claimsFrom(r).UserID, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) analyticsOutcomes(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.OutcomeAnalytics(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

// explain — «почему мне это предложили»: роль, курс, мероприятие, вакансия или шаг траектории.
func (s *Server) explain(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.Explain(r.Context(), claimsFrom(r).UserID, r.PathValue("kind"), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}
