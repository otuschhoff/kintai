package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/otuschhoff/kintai/approval"
	"github.com/otuschhoff/kintai/attendance"
	"github.com/otuschhoff/kintai/audit"
	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/config"
	"github.com/otuschhoff/kintai/db"
	"github.com/otuschhoff/kintai/domain"
	"github.com/otuschhoff/kintai/hradmin"
	"github.com/otuschhoff/kintai/leave"
	"github.com/otuschhoff/kintai/notify"
	"github.com/otuschhoff/kintai/reports"
	"github.com/otuschhoff/kintai/store"
	"github.com/otuschhoff/kintai/web"
)

const webTestSchema = `
CREATE TABLE PERSONAL (PEFINR INTEGER, PENR REAL, PEGUELTIG_AB TEXT, PEVNAME TEXT, PENAME TEXT, PEEMAIL TEXT, PEAKTIV INTEGER, PEEIN TEXT, PEAUS TEXT, PEGEB TEXT, PEABT TEXT, PEKST TEXT, PEGRP TEXT, PEAUSWEIS TEXT, PETERMINAL TEXT, PETARIF INTEGER, PEUG INTEGER, PEFEIER INTEGER);
CREATE TABLE WEBFREIGABENEU (WBFFINR INTEGER, WBFPENR INTEGER, WBFMODUL INTEGER, WBFEBENE INTEGER, WBFVORGESETZTER INTEGER, WBFVERTRETER INTEGER, WBFNURANTRAEGE INTEGER, WBFSOLLZEITPRUEFEN INTEGER);
CREATE TABLE AUSWEISWARTESCHLANGE (AWFINR INTEGER, AWPENR REAL);
CREATE TABLE STEMPELUNGEN (STFK INTEGER, STAUS TEXT, STFO TEXT, STZEIT TEXT, STTI INTEGER, STKZ TEXT);
CREATE TABLE BUCHUNGEN (BUFINR INTEGER, BUPENR REAL, BUTAG TEXT, BUTP1 INTEGER, BUSOLL TEXT, BUIST TEXT, BUPAUSE TEXT, BUSALDO TEXT, BUNV TEXT, BUFEHLER INTEGER);
CREATE TABLE BUZEITEN (BZFINR INTEGER, BZPENR REAL, BZTAG TEXT, BZLNR INTEGER, BZUK TEXT, BZUG TEXT, BZAK TEXT, BZAG TEXT, BZIST TEXT, BZPAUSE TEXT, BZNV TEXT, BZBS TEXT, BZFT INTEGER, BZLKZ INTEGER, BZBEM TEXT, BZAEND TEXT);
CREATE TABLE BUPAUSEN (BPFINR INTEGER, BPPENR REAL, BPTAG TEXT, BPLNR INTEGER, BPVON TEXT, BPBIS TEXT, BPZEIT TEXT, BPLKZ INTEGER, BPBEM TEXT, BPAEND TEXT);
CREATE TABLE PERSONENKALENDER (PKFINR INTEGER, PKPENR REAL, PKDATUM TEXT, PKBS1 TEXT, PKBS2 TEXT);
CREATE TABLE ZEITKONTENWERTE (ZWFINR INTEGER, ZWPENR REAL, ZWJAHR INTEGER, ZWMON INTEGER, ZWZKT INTEGER, ZWWV TEXT, ZWM TEXT, ZWMK TEXT);
CREATE TABLE BSCHLUESSEL (BSKN TEXT PRIMARY KEY, BSBEZ TEXT, BSEIN TEXT, BSART TEXT, BSPK TEXT, BSORUNDUNG INTEGER, BSOPAUSE INTEGER);
CREATE TABLE FEIERTAGE (FELNR INTEGER, FEDATUM TEXT, FEBEZ TEXT, FEHT INTEGER);
CREATE TABLE URLAUB (URFINR INTEGER, URPENR REAL, URJAHR INTEGER, URRVJ REAL, URVG REAL, URKO REAL, URAN REAL, URVERFR REAL, URGE REAL, URGP REAL, URREST REAL, URAEND TEXT);
CREATE TABLE URLAUBSGRUPPENBEZ (UBLNR INTEGER PRIMARY KEY, UBBEZGR TEXT, UBVERFALL TEXT);
CREATE TABLE URLAUBSGRUPPEN (UGLNR INTEGER, UGAB INTEGER, UGDA INTEGER, UGTAGE REAL, UGHART INTEGER);
CREATE TABLE URLAUBSKORREKTUR (FINR INTEGER, PENR INTEGER, Jahr INTEGER, Wert REAL, Benutzer TEXT, Datum TEXT, Bemerkung TEXT);
CREATE TABLE EINSTELLUNGEN (EIM TEXT, EIP TEXT, EIE TEXT);
CREATE TABLE TARIFBEARBEITUNGEN (TBFINR INTEGER, TBPENR REAL, TBTAG TEXT, TBKZ INTEGER);
CREATE TABLE ANTRAEGE (ANID INTEGER PRIMARY KEY AUTOINCREMENT, ANFINR INTEGER, ANPENR REAL, ANDATUMVON TEXT, ANDATUMBIS TEXT, ANBUCHUNGSSCHLUESSEL TEXT, ANAKTUELLEEBENE INTEGER, ANZIELEBENE INTEGER, ANSTORNID INTEGER, ANKOMMENTAR TEXT, ANSOLLZEIT INTEGER, ANFEIERTAG INTEGER, ANSAMSTAG INTEGER, ANSONNTAG INTEGER);
CREATE TABLE ANTRAGBEARBEITUNGHISTORY (ABHANTRAGSID INTEGER, ABHBEARBEITER INTEGER, ABHEBENE INTEGER, ABHDATUM TEXT, ABHKOMMENTAR TEXT);
CREATE TABLE BUCHUNGSANTRAEGE (BAID INTEGER PRIMARY KEY AUTOINCREMENT, BAFINR INTEGER, BAPENR REAL, BATAG TEXT, BAAKTUELLEEBENE INTEGER, BAKOMMENTAR TEXT);
CREATE TABLE BUCHUNGSANTRAEGETAG (BATBAID INTEGER, BATORIGLNR INTEGER, BATLKZ INTEGER, BATFT INTEGER, BATAK TEXT, BATAG TEXT, BATBS TEXT, BATBEM TEXT);
CREATE TABLE BUCHUNGSANTRAEGEPAUSE (BAPBAID INTEGER, BAPORIGLNR INTEGER, BAPLKZ INTEGER, BAPVON TEXT, BAPBIS TEXT, BAPBEM TEXT);
CREATE TABLE BUCHUNGSANTRAEGEHISTORY (BAHBAID INTEGER, BAHBEARBEITER INTEGER, BAHEBENE INTEGER, BAHDATUM TEXT, BAHKOMMENTAR TEXT);
CREATE TABLE SAMMELBUCHUNGEN (SmbId INTEGER PRIMARY KEY AUTOINCREMENT, SAUSER TEXT, SAFINR INTEGER, SAPENR REAL, SATAG TEXT, SALNR INTEGER, SAALTBS1 TEXT, SANEUBS1 TEXT, SATEXT TEXT);
CREATE TABLE AZGBEARBEITUNGEN (AZGFINR INTEGER, AZGPENR REAL, AZGTAG TEXT, AZGZEIT TEXT);
CREATE TABLE SAMMELEMAIL (SEID INTEGER PRIMARY KEY AUTOINCREMENT, SEANTRAGSID INTEGER, SEISTABWESENHEIT INTEGER);
CREATE TABLE SAMMELEMAILEMPFAENGER (SEESEID INTEGER, SEEWBID INTEGER);
INSERT INTO BSCHLUESSEL VALUES ('UG','Vacation','G','U','U',0,1);
INSERT INTO URLAUBSGRUPPENBEZ VALUES (17, 'DE 30d', '3112');
INSERT INTO URLAUBSGRUPPEN VALUES (17, 1, 0, 30, 0);
`

func newTestServer(t *testing.T) (*web.Server, *auth.SessionStore) {
	t.Helper()
	ctx := context.Background()
	h, err := db.OpenSQLite(ctx, config.SQLiteConfig{Path: ":memory:"})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, execErr := h.Writer().ExecContext(ctx, webTestSchema); execErr != nil {
		t.Fatalf("seed schema: %v", execErr)
	}
	st, err := store.New(h)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	jan1 := time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC)
	if upErr := st.UpsertEmployeeSlice(ctx, nil, domain.Employee{
		Key: domain.EmployeeKey{CompanyID: 1, EmployeeNo: 10}, ValidFrom: jan1,
		FirstName: "Alice", LastName: "Example", Active: true, HireDate: jan1,
		BadgeNo: "4200", VacationGroupID: 17,
	}); upErr != nil {
		t.Fatalf("seed emp: %v", upErr)
	}

	now := time.Date(2026, time.June, 10, 9, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return now }
	sessions := auth.NewSessionStore(30*time.Minute, 8*time.Hour, 64, true, nowFn)
	auditor := audit.New(nil)
	leaveSvc := leave.NewService(st, nowFn)
	attSvc := attendance.NewService(st, leaveSvc, auditor, nowFn)
	notifier, _ := notify.New(config.NotifyModeQueueDB, "", st, nil)
	appSvc := approval.NewService(st, leaveSvc, notifier, auditor, nowFn)
	hrSvc := hradmin.NewService(st, leaveSvc, nil, auditor, nowFn)
	pdf := reports.NewPDFRenderer("", nowFn)

	var cfg config.Config
	cfg.ApplyDefaults()
	cfg.Server.AllowInsecureHTTP = true
	readOnlyFalse := false
	cfg.Server.ReadOnly = &readOnlyFalse

	srv, err := web.NewServer(web.Dependencies{
		Config:     cfg,
		Auditor:    auditor,
		DB:         h,
		Store:      st,
		Sessions:   sessions,
		Attendance: attSvc,
		Leave:      leaveSvc,
		Approval:   appSvc,
		HRAdmin:    hrSvc,
		PDF:        pdf,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(srv.Close)
	return srv, sessions
}

func authCookie(store *auth.SessionStore, sid string) *http.Cookie {
	return &http.Cookie{Name: store.CookieName(), Value: sid, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode}
}

func TestWebSecurityHeadersRBACCSRFClockConflictAndDrain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	srv, sessions := newTestServer(t)

	empSess, err := sessions.Create(auth.Identity{
		Principal: "alice@corp.example.com", Role: auth.RoleEmployee, CompanyID: 1, EmployeeNo: 10, WebUserID: 10,
	})
	if err != nil {
		t.Fatalf("create emp session: %v", err)
	}

	// 1. Healthz + security headers.
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/healthz", http.NoBody))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Frame-Options") != "DENY" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("healthz got %d headers=%v", rec.Code, rec.Header())
	}

	// 2. Employee calling RoleHR endpoint -> 403.
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/hr/employees", http.NoBody)
	req.AddCookie(authCookie(sessions, empSess.ID))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("employee -> HR route got %d, want 403", rec.Code)
	}

	// 3. Employee POST /api/v1/clock without CSRF -> 403.
	body := `{"action":"B6","terminal_id":2305}`
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/clock", strings.NewReader(body))
	req.AddCookie(authCookie(sessions, empSess.ID))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("clock without CSRF got %d, want 403", rec.Code)
	}

	// 4. Employee POST /api/v1/clock with CSRF -> 201, duplicate -> 409 Conflict.
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/clock", strings.NewReader(body))
	req.AddCookie(authCookie(sessions, empSess.ID))
	req.Header.Set(auth.HeaderCSRF, empSess.CSRFToken)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("clock with CSRF got %d (%s), want 201", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/clock", strings.NewReader(body))
	req.AddCookie(authCookie(sessions, empSess.ID))
	req.Header.Set(auth.HeaderCSRF, empSess.CSRFToken)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate clock got %d, want 409", rec.Code)
	}

	// 5. Read-only drain mode rejects mutations with 503.
	srv.EnterReadOnly()
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/clock", strings.NewReader(`{"action":"B2","terminal_id":2305}`))
	req.AddCookie(authCookie(sessions, empSess.ID))
	req.Header.Set(auth.HeaderCSRF, empSess.CSRFToken)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("read-only drain mutation got %d, want 503", rec.Code)
	}
	srv.ExitReadOnly()
}

func TestWebExportAndSSENonBlocking(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	srv, sessions := newTestServer(t)

	empSess, err := sessions.Create(auth.Identity{
		Principal: "alice@corp.example.com", Role: auth.RoleEmployee, CompanyID: 1, EmployeeNo: 10,
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	payload, err := json.Marshal(struct {
		Format  string     `json:"format"`
		Title   string     `json:"title"`
		Headers []string   `json:"headers"`
		Rows    [][]string `json:"rows"`
	}{
		Format:  "csv",
		Title:   "Test",
		Headers: []string{"Name", "Note"},
		Rows:    [][]string{{"Alice", "=1+1"}},
	})
	if err != nil {
		t.Fatalf("marshal export body: %v", err)
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/export", bytes.NewReader(payload))
	req.AddCookie(authCookie(sessions, empSess.ID))
	req.Header.Set(auth.HeaderCSRF, empSess.CSRFToken)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "'=1+1") {
		t.Fatalf("export CSV got %d (%q)", rec.Code, rec.Body.String())
	}

	// Render own timesheet PDF -> 200 application/pdf; HR-only sickness PDF -> 403.
	pdfReq := `{"report_type":"timesheet","locale":"de","target":{"company_id":1,"employee_no":10},"data":{"EmployeeName":"Alice","Period":"2026-06"}}`
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/reports/pdf", strings.NewReader(pdfReq))
	req.AddCookie(authCookie(sessions, empSess.ID))
	req.Header.Set(auth.HeaderCSRF, empSess.CSRFToken)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.HasPrefix(rec.Body.Bytes(), []byte("%PDF-")) {
		t.Fatalf("PDF render got %d (%d bytes)", rec.Code, rec.Body.Len())
	}
	hrOnlyPDF := `{"report_type":"sickness_report","locale":"en","data":{}}`
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/reports/pdf", strings.NewReader(hrOnlyPDF))
	req.AddCookie(authCookie(sessions, empSess.ID))
	req.Header.Set(auth.HeaderCSRF, empSess.CSRFToken)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("employee -> HR PDF got %d, want 403", rec.Code)
	}

	// SSE hub drops events for a slow subscriber without blocking producers.
	ch, ok := srv.SSE().Subscribe()
	if !ok {
		t.Fatalf("expected SSE subscribe to succeed")
	}
	defer srv.SSE().Unsubscribe(ch)
	for range 100 {
		srv.SSE().Broadcast(web.SSEEvent{Type: "ping"})
	}
	if len(ch) == 0 {
		t.Fatalf("expected buffered SSE events")
	}
}

func TestDefaultServerIsReadOnlyAndAllowsReports(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var cfg config.Config
	cfg.ApplyDefaults()
	cfg.Server.AllowInsecureHTTP = true
	if !cfg.Server.EffectiveReadOnly() {
		t.Fatalf("expected EffectiveReadOnly() == true by default")
	}

	sessions := auth.NewSessionStore(30*time.Minute, 8*time.Hour, 16, true, nil)
	sess, err := sessions.Create(auth.Identity{Principal: "alice@corp.example.com", Role: auth.RoleEmployee, CompanyID: 1, EmployeeNo: 10})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	srv, err := web.NewServer(web.Dependencies{
		Config:   cfg,
		Sessions: sessions,
		PDF:      reports.NewPDFRenderer("", nil),
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()
	if !srv.IsReadOnly() {
		t.Fatalf("expected server to start in read-only mode by default")
	}

	// Mutating POST /api/v1/clock is rejected with 503.
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/clock", strings.NewReader(`{"action":"B1"}`))
	req.AddCookie(authCookie(sessions, sess.ID))
	req.Header.Set(auth.HeaderCSRF, sess.CSRFToken)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("default read-only POST /api/v1/clock got %d, want 503", rec.Code)
	}

	// Non-mutating POST /api/v1/export still succeeds in read-only mode.
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/export", strings.NewReader(`{"format":"csv","title":"RO","headers":["A"],"rows":[["1"]]}`))
	req.AddCookie(authCookie(sessions, sess.ID))
	req.Header.Set(auth.HeaderCSRF, sess.CSRFToken)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("read-only POST /api/v1/export got %d, want 200", rec.Code)
	}
}

func TestWebEndpointMatrixAndTrailingJSONRejection(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	srv, sessions := newTestServer(t)

	hrSess, err := sessions.Create(auth.Identity{
		Principal: "hr@corp.example.com", Role: auth.RoleHR, CompanyID: 1, EmployeeNo: 10, WebUserID: 10,
	})
	if err != nil {
		t.Fatalf("create hr session: %v", err)
	}

	// Trailing JSON garbage must be rejected with 400 Bad Request.
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/clock", strings.NewReader(`{"action":"B1"}{"extra":1}`))
	req.AddCookie(authCookie(sessions, hrSess.ID))
	req.Header.Set(auth.HeaderCSRF, hrSess.CSRFToken)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("trailing JSON got %d, want 400", rec.Code)
	}

	// Verify read endpoints across Employee & HR tiers return 200 OK.
	for _, path := range []string{
		"/api/v1/me",
		"/api/v1/dashboard",
		"/api/v1/timesheet/2026/6",
		"/api/v1/calendar/2026",
		"/api/v1/presence",
		"/api/v1/leave/balance/2026",
		"/api/v1/leave/project/2026?days=5.5",
		"/api/v1/hr/employees",
		"/api/v1/hr/booking-errors",
		"/api/v1/hr/azg-alerts",
	} {
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, path, http.NoBody)
		r.AddCookie(authCookie(sessions, hrSess.ID))
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s got %d (%s), want 200", path, w.Code, w.Body.String())
		}
	}

	// Logout clears session and subsequent /api/v1/me returns 401.
	logoutReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/auth/logout", http.NoBody)
	logoutReq.AddCookie(authCookie(sessions, hrSess.ID))
	logoutReq.Header.Set(auth.HeaderCSRF, hrSess.CSRFToken)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, logoutReq)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout got %d, want 204", rec.Code)
	}
	meReq := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/me", http.NoBody)
	meReq.AddCookie(authCookie(sessions, hrSess.ID))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, meReq)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("after logout /api/v1/me got %d, want 401", rec.Code)
	}
}
