package httpapi

import (
	"net/http"

	"github.com/pulse/career-assistant/internal/service"
)

func actorFrom(r *http.Request) service.Actor {
	c := claimsFrom(r)
	return service.Actor{ID: c.UserID, Role: c.Role}
}

func (s *Server) staffNotes(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.StaffNotes(r.Context(), actorFrom(r), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) addStaffNote(w http.ResponseWriter, r *http.Request) {
	var in service.StaffNoteInput
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.AddStaffNote(r.Context(), actorFrom(r), r.PathValue("id"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) updateStaffNote(w http.ResponseWriter, r *http.Request) {
	var in service.StaffNotePatch
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.UpdateStaffNote(r.Context(), actorFrom(r), r.PathValue("id"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) deleteStaffNote(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeleteStaffNote(r.Context(), actorFrom(r), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) staffTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	res, err := s.svc.StaffTasks(r.Context(), actorFrom(r), q.Get("scope"), q.Get("status"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}
