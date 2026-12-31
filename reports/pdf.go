// Package reports implements pure-Go bilingual (EN/DE) A4 PDF generation via
// github.com/otuschhoff/csspdf, streaming CSV/JSON/Excel (.xlsx) exports via
// github.com/otuschhoff/tblx/export, and rate-limited HR batch PDF emailing.
package reports

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"strings"
	"time"

	"github.com/otuschhoff/csspdf"

	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/domain"
)

// Error is a constant sentinel error type compatible with gochecknoglobals.
type Error string

// Error implements the error interface.
func (e Error) Error() string { return string(e) }

const (
	// ErrUnknownReport indicates an unrecognized [ReportType] was requested.
	ErrUnknownReport Error = "unknown report type"
	// ErrUnsupportedExportFormat indicates an unsupported table export format.
	ErrUnsupportedExportFormat Error = "unsupported export format"

	// LocaleEN renders English report labels.
	LocaleEN = "en"
	// LocaleDE renders German report labels.
	LocaleDE = "de"

	templateDir  = "templates"
	cssFileName  = "kintai.css"
	flowFileName = "flow.json"
	zeroHHMM     = "00:00"
)

//go:embed templates/*.html templates/*.css templates/*.json
var embeddedTemplates embed.FS

// ReportType identifies one of kintai's eight verified active A4 PDF report templates.
type ReportType string

const (
	// ReportTimesheet renders an employee's monthly timesheet (Buchungsbericht).
	ReportTimesheet ReportType = "timesheet"
	// ReportAnnualCalendar renders an employee's 12-month personal calendar (Personenkalender).
	ReportAnnualCalendar ReportType = "annual_calendar"
	// ReportVacationBalance renders remaining vacation balances (Resturlaubsbericht).
	ReportVacationBalance ReportType = "vacation_balance"
	// ReportAbsencePlan renders a multi-employee team absence plan (Abwesenheitsplan).
	ReportAbsencePlan ReportType = "absence_plan"
	// ReportTimeAccounts renders monthly ZEITKONTENWERTE summaries (Zeitkontenwerte-Uebersicht).
	ReportTimeAccounts ReportType = "time_accounts"
	// ReportSickness renders HR-only sickness statistics (Krankenstandsbericht).
	ReportSickness ReportType = "sickness_report"
	// ReportBookingDaysByKey renders HR-only days/hours grouped by booking key (Buchungstagebericht).
	ReportBookingDaysByKey ReportType = "booking_days_by_key"
	// ReportBookingErrors renders HR-only open BUFEHLER != 0 days (Fehlerbericht).
	ReportBookingErrors ReportType = "booking_errors"
)

// MinRole returns the minimum [auth.Role] required to generate rt.
func (rt ReportType) MinRole() auth.Role {
	switch rt {
	case ReportTimesheet, ReportAnnualCalendar, ReportVacationBalance:
		return auth.RoleEmployee
	case ReportAbsencePlan, ReportTimeAccounts:
		return auth.RoleManager
	case ReportSickness, ReportBookingDaysByKey, ReportBookingErrors:
		return auth.RoleHR
	default:
		return auth.RoleAdmin
	}
}

func (rt ReportType) templateFile() (string, error) {
	switch rt {
	case ReportTimesheet:
		return "timesheet.html", nil
	case ReportAnnualCalendar:
		return "annual_calendar.html", nil
	case ReportVacationBalance:
		return "vacation_balance.html", nil
	case ReportAbsencePlan:
		return "absence_plan.html", nil
	case ReportTimeAccounts:
		return "time_accounts.html", nil
	case ReportSickness:
		return "sickness_report.html", nil
	case ReportBookingDaysByKey:
		return "booking_days_by_key.html", nil
	case ReportBookingErrors:
		return "booking_errors.html", nil
	default:
		return "", fmt.Errorf("%w: %q", ErrUnknownReport, rt)
	}
}

// Labels holds localized column and header captions for EN/DE PDF templates.
type Labels struct {
	Employee    string
	Department  string
	Period      string
	Year        string
	Generated   string
	Date        string
	Target      string
	Actual      string
	Break       string
	Balance     string
	Code        string
	Total       string
	CarryOver   string
	Entitlement string
	Expired     string
	Taken       string
	Planned     string
	Remaining   string
	Account     string
	MonthTotal  string
	CappedTotal string
	Days        string
	Hours       string
	ErrorCode   string
}

// LocalizedLabels returns English or German report labels for locale.
func LocalizedLabels(locale string) Labels {
	if strings.EqualFold(strings.TrimSpace(locale), LocaleDE) {
		return Labels{
			Employee:    "Mitarbeiter",
			Department:  "Abteilung",
			Period:      "Zeitraum",
			Year:        "Jahr",
			Generated:   "Erstellt am",
			Date:        "Datum",
			Target:      "Soll",
			Actual:      "Ist",
			Break:       "Pause",
			Balance:     "Saldo",
			Code:        "Schluessel",
			Total:       "Gesamt",
			CarryOver:   "Vorjahr",
			Entitlement: "Anspruch",
			Expired:     "Verfall",
			Taken:       "Genommen",
			Planned:     "Geplant",
			Remaining:   "Rest",
			Account:     "Zeitkonto",
			MonthTotal:  "Monatswert",
			CappedTotal: "Gekappt",
			Days:        "Tage",
			Hours:       "Stunden",
			ErrorCode:   "Fehler",
		}
	}
	return Labels{
		Employee:    "Employee",
		Department:  "Department",
		Period:      "Period",
		Year:        "Year",
		Generated:   "Generated",
		Date:        "Date",
		Target:      "Target",
		Actual:      "Actual",
		Break:       "Break",
		Balance:     "Balance",
		Code:        "Code",
		Total:       "Total",
		CarryOver:   "Carry-Over",
		Entitlement: "Entitlement",
		Expired:     "Expired",
		Taken:       "Taken",
		Planned:     "Planned",
		Remaining:   "Remaining",
		Account:     "Account",
		MonthTotal:  "Month Total",
		CappedTotal: "Capped Total",
		Days:        "Days",
		Hours:       "Hours",
		ErrorCode:   "Error",
	}
}

// LocalizedTitle returns the bilingual report title for rt and locale.
func LocalizedTitle(rt ReportType, locale string) string {
	isDE := strings.EqualFold(strings.TrimSpace(locale), LocaleDE)
	switch rt {
	case ReportTimesheet:
		if isDE {
			return "Monatsbuchungsbericht"
		}
		return "Monthly Timesheet"
	case ReportAnnualCalendar:
		if isDE {
			return "Personenkalender"
		}
		return "Personal Annual Calendar"
	case ReportVacationBalance:
		if isDE {
			return "Resturlaubsbericht"
		}
		return "Remaining Vacation Balance"
	case ReportAbsencePlan:
		if isDE {
			return "Abwesenheitsplan"
		}
		return "Team Absence Plan"
	case ReportTimeAccounts:
		if isDE {
			return "Zeitkontenwerte-Uebersicht"
		}
		return "Time-Account Summary"
	case ReportSickness:
		if isDE {
			return "Krankenstandsbericht"
		}
		return "Sickness & Absence Statistics"
	case ReportBookingDaysByKey:
		if isDE {
			return "Buchungstagebericht nach Schluessel"
		}
		return "Booking Days by Key"
	case ReportBookingErrors:
		if isDE {
			return "Buchungsfehlerbericht"
		}
		return "Booking-Error Audit Report"
	default:
		return string(rt)
	}
}

// PDFRenderer renders bilingual A4 PDFs in pure Go via [csspdf].
type PDFRenderer struct {
	overrideDir string
	now         func() time.Time
}

// NewPDFRenderer constructs a [PDFRenderer] with optional [os.Root]-confined template overrideDir.
func NewPDFRenderer(overrideDir string, now func() time.Time) *PDFRenderer {
	if now == nil {
		now = time.Now
	}
	return &PDFRenderer{
		overrideDir: strings.TrimSpace(overrideDir),
		now:         now,
	}
}

// AuthorizeReport checks that caller meets the minimum RBAC role for rt and, for RoleEmployee,
// that targetEmp matches the caller's own employee binding.
func AuthorizeReport(caller auth.Identity, rt ReportType, targetEmp *domain.EmployeeKey) error {
	if !caller.Role.AtLeast(rt.MinRole()) {
		return domain.ErrForbidden
	}
	if caller.Role == auth.RoleEmployee && targetEmp != nil {
		if caller.CompanyID != targetEmp.CompanyID || caller.EmployeeNo != targetEmp.EmployeeNo {
			return domain.ErrForbidden
		}
	}
	return nil
}

// RenderBytes renders rt in locale ("en" or "de") into an in-memory PDF byte slice.
func (r *PDFRenderer) RenderBytes(
	ctx context.Context,
	rt ReportType,
	locale string,
	sourceData map[string]any,
) ([]byte, error) {
	input, err := r.buildInput(rt, locale, sourceData)
	if err != nil {
		return nil, err
	}
	pdfBytes, err := csspdf.RenderToBytesContext(ctx, input)
	if err != nil {
		return nil, fmt.Errorf("render pdf %s (%s): %w", rt, locale, err)
	}
	return pdfBytes, nil
}

// RenderToWriter streams the rendered PDF for rt in locale to out.
func (r *PDFRenderer) RenderToWriter(
	ctx context.Context,
	rt ReportType,
	locale string,
	sourceData map[string]any,
	out io.Writer,
) error {
	input, err := r.buildInput(rt, locale, sourceData)
	if err != nil {
		return err
	}
	if err := csspdf.RenderToWriterContext(ctx, input, out); err != nil {
		return fmt.Errorf("stream pdf %s (%s): %w", rt, locale, err)
	}
	return nil
}

func (r *PDFRenderer) buildInput(rt ReportType, locale string, sourceData map[string]any) (csspdf.RenderInput, error) {
	htmlFile, err := rt.templateFile()
	if err != nil {
		return csspdf.RenderInput{}, err
	}
	htmlBytes, err := r.readTemplateAsset(htmlFile)
	if err != nil {
		return csspdf.RenderInput{}, err
	}
	cssBytes, err := r.readTemplateAsset(cssFileName)
	if err != nil {
		return csspdf.RenderInput{}, err
	}
	flowBytes, err := r.readTemplateAsset(flowFileName)
	if err != nil {
		return csspdf.RenderInput{}, err
	}
	var flow csspdf.Flow
	if err := json.Unmarshal(flowBytes, &flow); err != nil {
		return csspdf.RenderInput{}, fmt.Errorf("decode flow json: %w", err)
	}

	loc := normalizeLocale(locale)
	enriched := map[string]any{
		"Title":        LocalizedTitle(rt, loc),
		"Subtitle":     "",
		"EmployeeName": "",
		"EmployeeKey":  "",
		"Period":       "",
		"Year":         r.now().UTC().Year(),
		"TotalTarget":  zeroHHMM,
		"TotalActual":  zeroHHMM,
		"TotalBreak":   zeroHHMM,
		"TotalBalance": zeroHHMM,
		"Rows":         []map[string]any{},
		"GeneratedAt":  r.now().UTC().Format("2006-01-02 15:04 UTC"),
	}
	maps.Copy(enriched, sourceData)
	enriched["L"] = LocalizedLabels(loc)

	return csspdf.RenderInput{
		Assets: csspdf.Assets{
			HTML:       string(htmlBytes),
			CSS:        string(cssBytes),
			Flow:       flow,
			SourceData: enriched,
		},
		PageFormat:    "A4",
		DefaultLocale: loc,
		Now:           r.now,
	}, nil
}

func (r *PDFRenderer) readTemplateAsset(name string) ([]byte, error) {
	if r.overrideDir != "" {
		root, err := os.OpenRoot(r.overrideDir)
		if err == nil {
			defer func() { _ = root.Close() }()
			if data, readErr := root.ReadFile(name); readErr == nil {
				return data, nil
			}
		}
	}
	data, err := embeddedTemplates.ReadFile(path.Join(templateDir, name))
	if err != nil {
		return nil, fmt.Errorf("read embedded template %q: %w", name, err)
	}
	return data, nil
}

func normalizeLocale(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), LocaleDE) {
		return LocaleDE
	}
	return LocaleEN
}
