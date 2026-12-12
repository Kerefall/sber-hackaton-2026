package httpapi

import (
	"net/http"
	"strings"
	"time"

	"github.com/pulse/career-assistant/internal/service"
)

func (s *Server) reportSheets(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"sheets": service.ReportSheets})
}

// exportReport — книга Excel с выбранными листами (?sheets=students,risks; без параметра — все).
func (s *Server) exportReport(w http.ResponseWriter, r *http.Request) {
	var sheets []string
	if v := r.URL.Query().Get("sheets"); v != "" {
		sheets = strings.Split(v, ",")
	}
	book, err := s.svc.ReportWorkbook(r.Context(), sheets)
	if err != nil {
		writeError(w, err)
		return
	}
	data, err := book.Bytes()
	if err != nil {
		writeError(w, err)
		return
	}
	// в выгрузке есть персональные данные студентов — фиксируем, кто и что выгрузил
	s.log.Info("report exported", "user", claimsFrom(r).UserID, "sheets", strings.Join(sheets, ","), "bytes", len(data))
	name := "pulse-report-" + time.Now().Format("2006-01-02") + ".xlsx"
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(200)
	_, _ = w.Write(data)
}
