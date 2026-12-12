package httpapi

import (
	"net/http"

	"github.com/pulse/career-assistant/internal/service"
)

// GET /api/v1/profile/compare?roles=id1,id2[,id3] — сравнение ролей для текущего студента.
// Без roles сравниваются 3 самые подходящие роли разных направлений.
func (s *Server) compareRoles(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.CompareRoles(r.Context(), claimsFrom(r).UserID, splitList(r.URL.Query().Get("roles")))
	reply(w, res, err)
}

// GET /api/v1/admin/students/{id}/compare?roles=... — то же сравнение в кабинете куратора.
func (s *Server) compareRolesForStudent(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.CompareRoles(r.Context(), r.PathValue("id"), splitList(r.URL.Query().Get("roles")))
	reply(w, res, err)
}

// POST /api/v1/profile/vacancy-analysis {text} | {vacancy_id} — разбор вакансии под профиль студента.
func (s *Server) analyzeVacancy(w http.ResponseWriter, r *http.Request) {
	var in service.VacancyInput
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.AnalyzeVacancy(r.Context(), claimsFrom(r).UserID, in)
	reply(w, res, err)
}
