// Package notify dispatches workflow notifications in one of three mutually exclusive
// modes: queue_db (dbo.SAMMELEMAIL* for seki's digest_mailer), ztmail (zero-trust
// Kerberos GSSAPI / mTLS SMTP via github.com/otuschhoff/ztmail/client), or disabled.
// Plaintext SMTP password authentication is intentionally unsupported.
package notify

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	ztclient "github.com/otuschhoff/ztmail/client"

	"github.com/otuschhoff/kintai/config"
	"github.com/otuschhoff/kintai/internal/textutil"
	"github.com/otuschhoff/kintai/store"
)

const (
	defaultSendTimeout = 15 * time.Second
	maxSubjectRunes    = 200
	maxBodyRunes       = 4096
)

// WorkflowNotice describes a workflow event notification for approvers or employees.
type WorkflowNotice struct {
	RequestID       int64
	IsAbsence       bool
	RecipientWebIDs []int
	RecipientEmails []string
	Subject         string
	Body            string
}

// MailSender abstracts ztmail delivery so unit tests can verify RFC 5322 rendering
// and sanitization without a live SMTP server.
type MailSender interface {
	Send(ctx context.Context, message ztclient.Message) (ztclient.Result, error)
}

// Notifier routes workflow notifications according to [config.NotifyMode].
type Notifier struct {
	mode   config.NotifyMode
	from   string
	st     *store.Store
	sender MailSender
}

// New constructs a [Notifier]. For [config.NotifyModeZTMail], pass a configured
// [*ztclient.Client] (or test [MailSender]); for [config.NotifyModeQueueDB], pass st.
func New(mode config.NotifyMode, from string, st *store.Store, sender MailSender) (*Notifier, error) {
	switch mode {
	case config.NotifyModeDisabled:
		return &Notifier{mode: mode}, nil
	case config.NotifyModeQueueDB:
		if st == nil {
			return nil, errors.New("notify: store is required for queue_db mode")
		}
		return &Notifier{mode: mode, st: st}, nil
	case config.NotifyModeZTMail:
		if sender == nil {
			return nil, errors.New("notify: ztmail sender is required for ztmail mode")
		}
		return &Notifier{mode: mode, from: strings.TrimSpace(from), sender: sender}, nil
	default:
		return nil, fmt.Errorf("%w: unsupported notify mode %q", config.ErrInvalidConfig, mode)
	}
}

// NewZTMailClient constructs a zero-trust [*ztclient.Client] from cfg (mTLS or GSSAPI — zero plaintext passwords).
func NewZTMailClient(cfg config.NotifyConfig) (*ztclient.Client, error) {
	opts := ztclient.Options{
		Domain:  strings.TrimSpace(cfg.Domain),
		Relay:   strings.TrimSpace(cfg.Relay),
		Port:    cfg.Port,
		Timeout: defaultSendTimeout,
	}
	switch strings.ToLower(strings.TrimSpace(cfg.TLSMode)) {
	case "implicit":
		opts.TLS = ztclient.TLSImplicit
	default:
		opts.TLS = ztclient.TLSRequired
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Auth)) {
	case "mtls":
		opts.Auth = ztclient.AuthMTLS
	case "mtls-external":
		opts.Auth = ztclient.AuthMTLSExternal
	default:
		opts.Auth = ztclient.AuthGSSAPI
	}
	if cfg.ClientCertPath != "" && cfg.ClientKeyPath != "" {
		cert, err := tls.LoadX509KeyPair(cfg.ClientCertPath, cfg.ClientKeyPath)
		if err != nil {
			return nil, fmt.Errorf("load ztmail mTLS keypair: %w", err)
		}
		opts.ClientCertificate = &cert
	}
	cli, err := ztclient.New(opts)
	if err != nil {
		return nil, fmt.Errorf("init ztmail client: %w", err)
	}
	return cli, nil
}

// Mode returns the configured [config.NotifyMode].
func (n *Notifier) Mode() config.NotifyMode {
	if n == nil {
		return config.NotifyModeDisabled
	}
	return n.mode
}

// Notify dispatches notice using the configured mode. In queue_db mode, tx is used
// so the digest entry commits atomically with the workflow state transition.
func (n *Notifier) Notify(ctx context.Context, tx store.Executor, notice WorkflowNotice) error {
	if n == nil || n.mode == config.NotifyModeDisabled {
		return nil
	}
	if n.mode == config.NotifyModeQueueDB {
		if len(notice.RecipientWebIDs) == 0 {
			return nil
		}
		if err := n.st.EnqueueDigestNotification(ctx, tx, notice.RequestID, notice.IsAbsence, notice.RecipientWebIDs); err != nil {
			return fmt.Errorf("enqueue digest notification: %w", err)
		}
		return nil
	}
	return n.sendDirect(ctx, notice)
}

func (n *Notifier) sendDirect(ctx context.Context, notice WorkflowNotice) error {
	recipients := sanitizeRecipients(notice.RecipientEmails)
	if len(recipients) == 0 {
		return nil
	}
	subject := textutil.SanitizeSingleLine(notice.Subject, maxSubjectRunes)
	body := textutil.SanitizeSingleLine(notice.Body, maxBodyRunes)
	rawMsg := buildRFC5322(n.from, recipients, subject, body)

	sendCtx, cancel := context.WithTimeout(ctx, defaultSendTimeout)
	defer cancel()
	if _, err := n.sender.Send(sendCtx, ztclient.Message{
		From:       n.from,
		Recipients: recipients,
		Data:       []byte(rawMsg),
	}); err != nil {
		return fmt.Errorf("ztmail send workflow notice: %w", err)
	}
	return nil
}

func sanitizeRecipients(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		cleaned := textutil.SanitizeSingleLine(r, maxSubjectRunes)
		if cleaned == "" {
			continue
		}
		addr, err := mail.ParseAddress(cleaned)
		if err != nil || strings.TrimSpace(addr.Address) == "" {
			continue
		}
		out = append(out, addr.Address)
	}
	return out
}

func buildRFC5322(from string, recipients []string, subject, body string) string {
	var b strings.Builder
	if from != "" {
		b.WriteString("From: " + textutil.SanitizeSingleLine(from, maxSubjectRunes) + "\r\n")
	}
	b.WriteString("To: " + strings.Join(recipients, ", ") + "\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("\r\n")
	b.WriteString(body)
	b.WriteString("\r\n")
	return b.String()
}
