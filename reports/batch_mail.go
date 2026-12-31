package reports

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"sync"
	"time"

	ztclient "github.com/otuschhoff/ztmail/client"

	"github.com/otuschhoff/kintai/audit"
	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/domain"
	"github.com/otuschhoff/kintai/internal/textutil"
	"github.com/otuschhoff/kintai/notify"
)

const (
	batchMailTimeout    = 15 * time.Second
	maxBatchMailWorkers = 4
	mimeBoundary        = "kintai-pdf-report-boundary-v1"
	b64LineWidth        = 76
	maxMailHeaderSize   = 200
	maxMailBodySize     = 2048
)

// BatchPDFItem represents one rendered PDF report to email to an employee.
type BatchPDFItem struct {
	RecipientEmail string
	Subject        string
	Body           string
	Filename       string
	PDFBytes       []byte
}

// BatchMailResult summarizes how many emails succeeded or failed in a batch dispatch.
type BatchMailResult struct {
	Sent   int      `json:"sent"`
	Failed int      `json:"failed"`
	Errors []string `json:"errors,omitempty"`
}

// SendBatchPDFEmails emails rendered PDF reports to employees via a zero-trust [notify.MailSender]
// (requiring RoleHR+), encoding each PDF as an RFC 2045 multipart/mixed attachment and auditing every send.
func SendBatchPDFEmails(
	ctx context.Context,
	actor auth.Identity,
	from string,
	sender notify.MailSender,
	auditor *audit.Logger,
	items []BatchPDFItem,
) (BatchMailResult, error) {
	if !actor.Role.AtLeast(auth.RoleHR) {
		return BatchMailResult{}, domain.ErrForbidden
	}
	if sender == nil {
		return BatchMailResult{}, errors.New("batch pdf mailer: ztmail sender is required")
	}

	var res BatchMailResult
	if len(items) == 0 {
		return res, nil
	}

	workerCount := min(maxBatchMailWorkers, len(items))
	jobs := make(chan BatchPDFItem, len(items))
	for _, it := range items {
		jobs <- it
	}
	close(jobs)

	var mu sync.Mutex
	var wg sync.WaitGroup
	for range workerCount {
		wg.Go(func() {
			for item := range jobs {
				if ctx.Err() != nil {
					return
				}
				err := sendOnePDFSafe(ctx, from, sender, item)
				mu.Lock()
				if err != nil {
					res.Failed++
					res.Errors = append(res.Errors, err.Error())
				} else {
					res.Sent++
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	if auditor != nil {
		auditor.Record(ctx, audit.Event{
			Actor:   actor.ActorLabel(),
			Role:    actor.Role.String(),
			Action:  "reports.batch_email",
			Target:  fmt.Sprintf("recipients:%d", len(items)),
			Outcome: audit.OutcomeSuccess,
			Detail:  fmt.Sprintf("sent=%d failed=%d", res.Sent, res.Failed),
		})
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return res, fmt.Errorf("batch pdf mail canceled: %w", ctxErr)
	}
	return res, nil
}

func sendOnePDFSafe(ctx context.Context, from string, sender notify.MailSender, item BatchPDFItem) error {
	var sendErr error
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				sendErr = fmt.Errorf("panic sending pdf to %s: %v", item.RecipientEmail, rec)
			}
		}()
		sendErr = sendOnePDF(ctx, from, sender, item)
	}()
	return sendErr
}

func sendOnePDF(ctx context.Context, from string, sender notify.MailSender, item BatchPDFItem) error {
	addr, err := mail.ParseAddress(textutil.SanitizeSingleLine(item.RecipientEmail, maxMailHeaderSize))
	if err != nil || strings.TrimSpace(addr.Address) == "" {
		return fmt.Errorf("invalid recipient email %q", item.RecipientEmail)
	}
	if len(item.PDFBytes) == 0 {
		return fmt.Errorf("empty pdf payload for %s", addr.Address)
	}
	raw := buildMultipartPDFMessage(from, addr.Address, item.Subject, item.Body, item.Filename, item.PDFBytes)
	sendCtx, cancel := context.WithTimeout(ctx, batchMailTimeout)
	defer cancel()
	if _, err := sender.Send(sendCtx, ztclient.Message{
		From:       strings.TrimSpace(from),
		Recipients: []string{addr.Address},
		Data:       []byte(raw),
	}); err != nil {
		return fmt.Errorf("send pdf to %s: %w", addr.Address, err)
	}
	return nil
}

func buildMultipartPDFMessage(from, to, subject, body, filename string, pdfBytes []byte) string {
	safeFile := textutil.SanitizeSingleLine(filename, maxMailHeaderSize)
	safeFile = strings.ReplaceAll(safeFile, `"`, "")
	if safeFile == "" {
		safeFile = "report.pdf"
	}

	var b strings.Builder
	if f := textutil.SanitizeSingleLine(from, maxMailHeaderSize); f != "" {
		b.WriteString("From: " + f + "\r\n")
	}
	b.WriteString("To: " + to + "\r\n")
	b.WriteString("Subject: " + textutil.SanitizeSingleLine(subject, maxMailHeaderSize) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: multipart/mixed; boundary=\"" + mimeBoundary + "\"\r\n\r\n")
	b.WriteString("--" + mimeBoundary + "\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
	b.WriteString(textutil.SanitizeSingleLine(body, maxMailBodySize) + "\r\n\r\n")
	b.WriteString("--" + mimeBoundary + "\r\n")
	b.WriteString("Content-Type: application/pdf; name=\"" + safeFile + "\"\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("Content-Disposition: attachment; filename=\"" + safeFile + "\"\r\n\r\n")

	encoded := base64.StdEncoding.EncodeToString(pdfBytes)
	for i := 0; i < len(encoded); i += b64LineWidth {
		end := min(i+b64LineWidth, len(encoded))
		b.WriteString(encoded[i:end] + "\r\n")
	}
	b.WriteString("--" + mimeBoundary + "--\r\n")
	return b.String()
}
