package httpapi

import "net/http"

// staleSteps — какие шаги траектории устарели и чем их заменить.
func (s *Server) staleSteps(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.StaleSteps(r.Context(), claimsFrom(r).UserID, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"stale": res})
}

// refreshTrajectory заменяет устаревшие шаги актуальными элементами каталога.
func (s *Server) refreshTrajectory(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.RefreshTrajectory(r.Context(), claimsFrom(r).UserID, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

// catalogFreshness — отчёт о свежести каталога для администратора и методиста.
func (s *Server) catalogFreshness(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.CatalogFreshness(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}
