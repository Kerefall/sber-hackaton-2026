package httpapi

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/service"
)

// importAbility принимает выгрузку тестов способностей: тело запроса — .xlsx или multipart (поле file).
func (s *Server) importAbility(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 10<<20)
	var data []byte
	var err error
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err = r.ParseMultipartForm(10 << 20); err == nil {
			f, _, ferr := r.FormFile("file")
			if ferr != nil {
				writeError(w, fmt.Errorf("%w: в форме нет файла (поле file)", domain.ErrValidation))
				return
			}
			defer f.Close()
			data, err = io.ReadAll(f)
		}
	} else {
		data, err = io.ReadAll(r.Body)
	}
	if err != nil {
		writeError(w, fmt.Errorf("%w: не удалось прочитать файл (не больше 10 МБ): %v", domain.ErrValidation, err))
		return
	}
	rep, err := s.svc.ImportAbilityXLSX(r.Context(), data, r.URL.Query().Get("dry_run") == "true")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, rep)
}

func (s *Server) integrationAbility(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Results []service.AbilityResultInput `json:"results"`
	}
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	rep, err := s.svc.ImportAbilityResults(r.Context(), in.Results)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, rep)
}

func (s *Server) linkPersonID(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PersonID string `json:"person_id"`
	}
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	if err := s.svc.LinkPersonID(r.Context(), r.PathValue("id"), in.PersonID); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.MyAbility(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) myAbility(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.MyAbility(r.Context(), claimsFrom(r).UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) competencyModel(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"model": "Модель компетенций Сбера 2026", "competencies": service.CompetencyModel()})
}

func (s *Server) myCompetencies(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.MyCompetencies(r.Context(), claimsFrom(r).UserID, r.URL.Query().Get("role_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}
