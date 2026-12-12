package httpapi

import (
	"net/http"
	"strings"

	"github.com/pulse/career-assistant/internal/service"
)

func splitList(v string) []string {
	var out []string
	for _, x := range strings.Split(v, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// GET /api/v1/catalog/search?q=...&kinds=role,course&format=online&limit=10
func (s *Server) searchCatalog(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	res, err := s.svc.SearchCatalog(r.Context(), service.SearchInput{
		Query: q.Get("q"), Kinds: splitList(q.Get("kinds")), Format: q.Get("format"), Limit: qInt(r, "limit", 10),
	})
	reply(w, res, err)
}

// GET /api/v1/catalog/{kind}/{id}/similar?kinds=course&limit=5
func (s *Server) similarItems(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.SimilarItems(r.Context(), r.PathValue("kind"), r.PathValue("id"),
		splitList(r.URL.Query().Get("kinds")), qInt(r, "limit", 5))
	reply(w, res, err)
}

func (s *Server) semanticStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.SemanticStatus())
}

// POST /api/v1/admin/semantic/reindex?force=true
func (s *Server) semanticReindex(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.Reindex(r.Context(), r.URL.Query().Get("force") == "true")
	reply(w, res, err)
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}
