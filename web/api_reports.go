package web

import (
	"bytes"
	"net/http"
	"strings"

	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/domain"
	"github.com/otuschhoff/kintai/internal/textutil"
	"github.com/otuschhoff/kintai/reports"
)

const maxFilenameRunes = 64

func (s *Server) registerReportRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/reports/pdf", s.guard(auth.RoleEmployee, http.HandlerFunc(s.handleRenderPDF)))
	mux.Handle("POST /api/v1/export", s.guard(auth.RoleEmployee, http.HandlerFunc(s.handleExportTable)))
}

type renderPDFBody struct {
	ReportType reports.ReportType  `json:"report_type"`
	Locale     string              `json:"locale"`
	Target     *domain.EmployeeKey `json:"target,omitempty"`
	Data       map[string]any      `json:"data"`
}

func (s *Server) handleRenderPDF(w http.ResponseWriter, r *http.Request) {
	var body renderPDFBody
	if err := s.decodeJSON(w, r, &body); err != nil {
		writeDomainError(w, err)
		return
	}
	if err := reports.AuthorizeReport(actorFromRequest(r), body.ReportType, body.Target); err != nil {
		writeDomainError(w, err)
		return
	}
	locale := ResolveRequestLocale(r, body.Locale)
	pdfBytes, err := s.deps.PDF.RenderBytes(r.Context(), body.ReportType, locale, body.Data)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	safeName := strings.ReplaceAll(textutil.SanitizeSingleLine(string(body.ReportType), maxFilenameRunes), `"`, "")
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Language", locale)
	w.Header().Set("Vary", "Accept-Language")
	w.Header().Set("Content-Disposition", `inline; filename="`+safeName+`.pdf"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pdfBytes) //nolint:gosec // G705: binary PDF output served with Content-Type: application/pdf and X-Content-Type-Options: nosniff
}

type exportTableBody struct {
	Format  reports.ExportFormat `json:"format"`
	Title   string               `json:"title"`
	Headers []string             `json:"headers"`
	Rows    [][]string           `json:"rows"`
}

func (s *Server) handleExportTable(w http.ResponseWriter, r *http.Request) {
	var body exportTableBody
	if err := s.decodeJSON(w, r, &body); err != nil {
		writeDomainError(w, err)
		return
	}
	var buf bytes.Buffer
	if err := reports.WriteExport(r.Context(), body.Format, reports.ExportTable{
		Title:   body.Title,
		Headers: body.Headers,
		Rows:    body.Rows,
	}, &buf); err != nil {
		writeDomainError(w, err)
		return
	}

	switch reports.ExportFormat(strings.ToLower(strings.TrimSpace(string(body.Format)))) {
	case reports.FormatCSV:
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=\"export.csv\"")
	case reports.FormatXLSX:
		w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
		w.Header().Set("Content-Disposition", "attachment; filename=\"export.xlsx\"")
	case reports.FormatJSON:
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=\"export.json\"")
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}
