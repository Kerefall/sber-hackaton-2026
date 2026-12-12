package httpapi

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/pulse/career-assistant/internal/domain"
	"github.com/pulse/career-assistant/internal/service"
)

// upsertCatalog — POST /admin/catalog/{kind} (создать) и PUT /admin/catalog/{kind}/{id} (обновить).
func (s *Server) upsertCatalog(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	var (
		res     any
		unknown []string
		err     error
	)
	switch r.PathValue("kind") {
	case "skills":
		var sk domain.Skill
		if err = decode(r, &sk); err == nil {
			if id != "" {
				sk.ID = id
			}
			err = s.svc.SaveSkill(ctx, sk)
			res = sk
		}
	case "roles":
		var v domain.JobRole
		if err = decode(r, &v); err == nil {
			v.ID = id
			unknown, err = s.svc.SaveRole(ctx, &v)
			res = v
		}
	case "courses":
		var v domain.Course
		if err = decode(r, &v); err == nil {
			v.ID = id
			unknown, err = s.svc.SaveCourse(ctx, &v)
			res = v
		}
	case "events":
		var v domain.Event
		if err = decode(r, &v); err == nil {
			v.ID = id
			unknown, err = s.svc.SaveEvent(ctx, &v)
			res = v
		}
	case "vacancies":
		var v domain.Vacancy
		if err = decode(r, &v); err == nil {
			v.ID = id
			unknown, err = s.svc.SaveVacancy(ctx, &v)
			res = v
		}
	default:
		err = domain.ErrNotFound
	}
	if err != nil {
		writeError(w, err)
		return
	}
	status := 201
	if id != "" {
		status = 200
	}
	writeJSON(w, status, map[string]any{"item": res, "unknown_skills": nonNil(unknown)})
}

func (s *Server) deleteCatalog(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeleteCatalogItem(r.Context(), r.PathValue("kind"), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) importCatalog(w http.ResponseWriter, r *http.Request) {
	var in service.ImportPayload
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	rep, err := s.svc.Import(r.Context(), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, rep)
}

func (s *Server) analyticsOverview(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.Overview(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) analyticsRoles(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.RoleStats(r.Context())
	respond(w, res, err)
}

func (s *Server) analyticsGaps(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.SkillGaps(r.Context())
	respond(w, res, err)
}

func (s *Server) analyticsDemand(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.CatalogDemand(r.Context())
	respond(w, res, err)
}

func (s *Server) analyticsFunnel(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.Funnel(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) analyticsCoverage(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.CatalogCoverage(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) analyticsLLM(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.LLMUsage(r.Context())
	respond(w, res, err)
}

func (s *Server) safetyFlags(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.SafetyFlags(r.Context(), r.URL.Query().Get("open") != "false")
	respond(w, res, err)
}

func (s *Server) resolveFlag(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.ResolveSafetyFlag(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "resolved"})
}

func (s *Server) listStudents(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ListUsers(r.Context(), "student", qInt(r, "limit", 50), qInt(r, "offset", 0))
	respond(w, res, err)
}

func (s *Server) studentCard(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.StudentCard(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    string          `json:"email"`
		Password string          `json:"password"`
		FullName string          `json:"full_name"`
		Role     domain.UserRole `json:"role"`
	}
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	u, err := s.svc.CreateStaff(r.Context(), in.Email, in.Password, in.FullName, in.Role)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, u)
}

func (s *Server) riskReport(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.RiskReport(r.Context(), r.URL.Query().Get("level"), r.URL.Query().Get("include_hidden") == "true")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) ackRisk(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Note string `json:"note"`
	}
	if r.ContentLength != 0 {
		if err := decode(r, &in); err != nil {
			writeError(w, err)
			return
		}
	}
	res, err := s.svc.AckRisk(r.Context(), claimsFrom(r).UserID, r.PathValue("id"), in.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) analyticsRatings(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.CatalogRatings(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": res,
		"scale": "-1 / 1 — не нравится / нравится; 2..5 — звёзды (2 — плохо, 3 — нейтрально, 4–5 — хорошо). Учитывается последняя оценка каждого студента."})
}

// importCSV принимает таблицу как тело запроса (text/csv) или как файл в multipart/form-data (поле file).
func (s *Server) importCSV(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	r.Body = http.MaxBytesReader(w, r.Body, 5<<20)
	var data []byte
	var err error
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err = r.ParseMultipartForm(5 << 20); err == nil {
			f, _, ferr := r.FormFile("file")
			if ferr != nil {
				writeError(w, fmt.Errorf("%w: в форме нет файла (поле file)", domain.ErrValidation))
				return
			}
			defer f.Close()
			data, err = io.ReadAll(f)
		}
		if k := r.FormValue("kind"); k != "" && q.Get("kind") == "" {
			q.Set("kind", k)
		}
	} else {
		data, err = io.ReadAll(r.Body)
	}
	if err != nil {
		writeError(w, fmt.Errorf("%w: не удалось прочитать файл (не больше 5 МБ): %v", domain.ErrValidation, err))
		return
	}
	rep, err := s.svc.ImportCSV(r.Context(), q.Get("kind"), data, q.Get("dry_run") == "true", q.Get("skip_invalid") == "true")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, rep)
}

func (s *Server) csvTemplate(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	t, err := service.CSVTemplate(kind)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+kind+`.csv"`)
	_, _ = w.Write([]byte(t))
}

// ---------- A/B-проверка промптов ----------

func (s *Server) listExperiments(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ListExperiments(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"experiments": res})
}

func (s *Server) createExperiment(w http.ResponseWriter, r *http.Request) {
	var in service.ExperimentInput
	if err := decode(r, &in); err != nil {
		writeError(w, err)
		return
	}
	res, err := s.svc.CreateExperiment(r.Context(), claimsFrom(r).UserID, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, res)
}

func (s *Server) startExperiment(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.StartExperiment(r.Context(), r.PathValue("id"))
	respondOne(w, res, err)
}

func (s *Server) stopExperiment(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Winner string `json:"winner"`
	}
	if r.ContentLength != 0 {
		if err := decode(r, &in); err != nil {
			writeError(w, err)
			return
		}
	}
	res, err := s.svc.StopExperiment(r.Context(), r.PathValue("id"), in.Winner)
	respondOne(w, res, err)
}

func (s *Server) experimentResults(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ExperimentResults(r.Context(), r.PathValue("id"))
	respondOne(w, res, err)
}

func respondOne(w http.ResponseWriter, v any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, v)
}
