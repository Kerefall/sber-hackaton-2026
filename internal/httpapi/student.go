package httpapi

import (
	"errors"
	"io"
	"net/http"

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
