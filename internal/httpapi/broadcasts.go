package httpapi

import (
	"net/http"

	"github.com/pulse/career-assistant/internal/service"
)

func (s *Server) previewBroadcast(w http.ResponseWriter, r *http.Request) {
	var in service.BroadcastSegmentInput
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.PreviewBroadcast(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) sendBroadcast(w http.ResponseWriter, r *http.Request) {
	var in service.BroadcastInput
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.SendBroadcast(r.Context(), actorFrom(r), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) listBroadcasts(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ListBroadcasts(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"broadcasts": res})
}
