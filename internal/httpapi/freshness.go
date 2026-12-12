package httpapi

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/pulse/career-assistant/internal/domain"
)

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

// analyticsCohorts — когорты регистрации, удержание по неделям и воронка.
func (s *Server) analyticsCohorts(w http.ResponseWriter, r *http.Request) {
	weeks := 0
	if v := r.URL.Query().Get("weeks"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			writeError(w, fmt.Errorf("%w: weeks — число от 1 до 52", domain.ErrValidation))
			return
		}
		weeks = n
	}
	res, err := s.svc.CohortAnalytics(r.Context(), weeks)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}
