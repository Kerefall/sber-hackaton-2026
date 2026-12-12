package httpapi

import (
	"net/http"

	"github.com/pulse/career-assistant/internal/service"
)

func (s *Server) listApplications(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.Applications(r.Context(), claimsFrom(r).UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) addApplication(w http.ResponseWriter, r *http.Request) {
	var in service.ApplicationInput
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.AddApplication(r.Context(), claimsFrom(r).UserID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) updateApplication(w http.ResponseWriter, r *http.Request) {
	var in service.ApplicationPatch
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.UpdateApplication(r.Context(), claimsFrom(r).UserID, r.PathValue("id"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) deleteApplication(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeleteApplication(r.Context(), claimsFrom(r).UserID, r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) analyticsApplications(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ApplicationAnalytics(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}
