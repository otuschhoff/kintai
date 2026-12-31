package reports_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	ztclient "github.com/otuschhoff/ztmail/client"

	"github.com/otuschhoff/kintai/audit"
	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/domain"
	"github.com/otuschhoff/kintai/reports"
)

func TestRenderAllEightBilingualPDFs(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 31, 10, 0, 0, 0, time.UTC)
	renderer := reports.NewPDFRenderer("", func() time.Time { return now })
	ctx := context.Background()

	allReports := []reports.ReportType{
		reports.ReportTimesheet,
		reports.ReportAnnualCalendar,
		reports.ReportVacationBalance,
		reports.ReportAbsencePlan,
		reports.ReportTimeAccounts,
		reports.ReportSickness,
		reports.ReportBookingDaysByKey,
		reports.ReportBookingErrors,
	}

	sampleData := map[string]any{
		"Subtitle":     "2026-12",
		"EmployeeName": "Alice Example",
		"EmployeeKey":  "1/101",
		"Period":       "2026-12-01 .. 2026-12-31",
		"Year":         2026,
		"TotalTarget":  "160:00",
		"TotalActual":  "162:30",
		"TotalBreak":   "10:00",
		"TotalBalance": "+02:30",
		"Rows": []map[string]any{
			{
				"Employee": "Alice Example", "Department": "ENG", "Date": "2026-12-01",
				"Target": "08:00", "Actual": "08:15", "Break": "00:30", "Balance": "+00:15",
				"Code": "A", "Code1": "UG", "Code2": "", "CarryOver": "2.00", "Entitlement": "30.00",
				"Expired": "0.00", "Taken": "20.00", "Planned": "2.00", "Remaining": "10.00",
				"Account": "100 Flextime", "MonthTotal": "+12:30", "CappedTotal": "+12:30",
				"Days": "3.00", "Hours": "24:00", "ErrorCode": 1,
			},
		},
	}

	for _, rt := range allReports {
		for _, locale := range []string{reports.LocaleEN, reports.LocaleDE} {
			pdfBytes, err := renderer.RenderBytes(ctx, rt, locale, sampleData)
			if err != nil {
				t.Fatalf("RenderBytes(%s, %s) failed: %v", rt, locale, err)
			}
			if len(pdfBytes) < 200 || !bytes.HasPrefix(pdfBytes, []byte("%PDF-")) {
				t.Fatalf("RenderBytes(%s, %s) produced invalid PDF (%d bytes)", rt, locale, len(pdfBytes))
			}
		}
	}
}

func TestAuthorizeReportRBAC(t *testing.T) {
	t.Parallel()

	emp := auth.Identity{Role: auth.RoleEmployee, CompanyID: 1, EmployeeNo: 10}
	own := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 10}
	other := domain.EmployeeKey{CompanyID: 1, EmployeeNo: 99}

	if err := reports.AuthorizeReport(emp, reports.ReportTimesheet, &own); err != nil {
		t.Fatalf("employee own timesheet denied: %v", err)
	}
	if err := reports.AuthorizeReport(emp, reports.ReportTimesheet, &other); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("employee other timesheet err = %v, want ErrForbidden", err)
	}
	if err := reports.AuthorizeReport(emp, reports.ReportSickness, &own); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("employee HR-only report err = %v, want ErrForbidden", err)
	}
	hr := auth.Identity{Role: auth.RoleHR}
	if err := reports.AuthorizeReport(hr, reports.ReportSickness, &other); err != nil {
		t.Fatalf("HR sickness report denied: %v", err)
	}
}

func TestWriteExportCSVJSONXLSXAndFormulaSanitization(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tbl := reports.ExportTable{
		Title:   "Timesheet",
		Headers: []string{"Employee", "Note"},
		Rows:    [][]string{{"Alice", "=CMD|' /C calc'!A0"}, {"Bob", "Normal"}},
	}

	var csvBuf bytes.Buffer
	if err := reports.WriteExport(ctx, reports.FormatCSV, tbl, &csvBuf); err != nil {
		t.Fatalf("WriteExport CSV: %v", err)
	}
	if !strings.Contains(csvBuf.String(), "'=CMD") {
		t.Fatalf("CSV formula injection not neutralized: %q", csvBuf.String())
	}

	var jsonBuf bytes.Buffer
	if err := reports.WriteExport(ctx, reports.FormatJSON, tbl, &jsonBuf); err != nil {
		t.Fatalf("WriteExport JSON: %v", err)
	}
	if !strings.Contains(jsonBuf.String(), `"Alice"`) {
		t.Fatalf("unexpected JSON export: %q", jsonBuf.String())
	}

	var xlsxBuf bytes.Buffer
	if err := reports.WriteExport(ctx, reports.FormatXLSX, tbl, &xlsxBuf); err != nil {
		t.Fatalf("WriteExport XLSX: %v", err)
	}
	// XLSX is a ZIP archive starting with PK\x03\x04.
	if !bytes.HasPrefix(xlsxBuf.Bytes(), []byte("PK\x03\x04")) {
		t.Fatalf("invalid XLSX header (%d bytes)", xlsxBuf.Len())
	}
}

type fakePDFSender struct {
	mu      sync.Mutex
	sent    []ztclient.Message
	panicOn string
}

func (f *fakePDFSender) Send(_ context.Context, msg ztclient.Message) (ztclient.Result, error) {
	if f.panicOn != "" && len(msg.Recipients) > 0 && msg.Recipients[0] == f.panicOn {
		panic("simulated sender panic")
	}
	f.mu.Lock()
	f.sent = append(f.sent, msg)
	f.mu.Unlock()
	return ztclient.Result{}, nil
}

func TestSendBatchPDFEmailsAndPanicRecovery(t *testing.T) {
	t.Parallel()

	sender := &fakePDFSender{panicOn: "panic@corp.example.com"}
	var auditBuf bytes.Buffer
	hr := auth.Identity{Principal: "hr@corp.example.com", Role: auth.RoleHR}
	res, err := reports.SendBatchPDFEmails(context.Background(), hr, "kintai@corp.example.com", sender, audit.New(&auditBuf), []reports.BatchPDFItem{
		{
			RecipientEmail: "alice@corp.example.com",
			Subject:        "Monthly Timesheet 2026-12",
			Body:           "Please find your timesheet attached.",
			Filename:       "timesheet-2026-12.pdf",
			PDFBytes:       []byte("%PDF-1.4 sample"),
		},
		{
			RecipientEmail: "panic@corp.example.com",
			Subject:        "Panic test",
			Body:           "Triggers panic",
			Filename:       "panic.pdf",
			PDFBytes:       []byte("%PDF-1.4 sample"),
		},
		{
			RecipientEmail: "bad-address",
			Subject:        "Invalid",
			Body:           "Invalid",
			Filename:       "bad.pdf",
			PDFBytes:       []byte("%PDF-1.4 sample"),
		},
	})
	if err != nil || res.Sent != 1 || res.Failed != 2 || len(sender.sent) != 1 {
		t.Fatalf("SendBatchPDFEmails = (%+v, %v)", res, err)
	}
	raw := string(sender.sent[0].Data)
	if !strings.Contains(raw, "Content-Type: application/pdf") || !strings.Contains(auditBuf.String(), "reports.batch_email") {
		t.Fatalf("unexpected MIME/audit output")
	}
}
