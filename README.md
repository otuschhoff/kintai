<p align="center">
  <img src="./docs/logo.svg" alt="kintai (勤怠) logo" width="96" height="96" />
</p>

# kintai (勤怠)

Clean-room, single-binary Go (`CGO_ENABLED=0`) + embedded Svelte 5 web application for employee, manager, and HR time-attendance & leave management.

- **Design Specification:** [docs/design-spec.md](./docs/design-spec.md)
- **Two-Tier SQLite Strategy:** [docs/sqlite-strategy.md](./docs/sqlite-strategy.md)
- **Schema Modernization Notes:** [docs/improvements.md](./docs/improvements.md)
- **Brand Logo:** [docs/logo.svg](./docs/logo.svg)

## Key Capabilities

- **Employee & Manager Self-Service:** Personal dashboard, monthly timesheet, annual calendar, virtual web clock-in/out, multi-level absence & time-booking correction workflows with substitute approvers, and privacy-respecting live Presence Board.
- **Deterministic Vacation Engine:** Exact fixed-point `CentiDays` (`int64`, zero `float64`) calculations for annual entitlements, tenure bonuses, mid-year join/leave pro-rata, half-day rounding, and `ddMM` carry-over expiry with continuous-block protection.
- **HR Administration:** Direct sickness & bulk bookings (with dry-run preview and automatic leave restoration on sick-over-vacation replacement), `Einzelkorrektur` day editing, booking-error triage, manual time-account overrides, effective-dated employee lifecycle & offboarding cleanup, approval-chain editing, and Working-Hours Act (`AZG`) alerts.
- **Pure-Go Bilingual Reports & Exports:** 8 EN/DE A4 PDF templates via `github.com/otuschhoff/csspdf` (zero browser/RDLC), streaming CSV/JSON/Excel (`.xlsx`) exports via `github.com/otuschhoff/tblx` with formula-injection neutralization, and HR batch PDF emailing via `github.com/otuschhoff/ztmail`.
- **Enterprise Auth & Security:** Microsoft Entra ID OIDC (Authorization Code + PKCE) and Kerberos HTTP Negotiate (`SPNEGO/GSSAPI` via `github.com/otuschhoff/adkit` / `github.com/otuschhoff/gokrb5/v9`, NTLM rejected fail-closed), zero local passwords, `server.read_only: true` by default.
- **Dual-Backend Storage & Zero-Loss Migration:** Runs against SQL Server (Kerberos/GSSAPI + mandatory TLS), `mssql+sync` online replication, or pure local `modernc.org/sqlite` (WAL, split reader/writer pools, `VACUUM INTO` hot backups, SHA-256 verification, controlled read-only cutover).

## Build & Verify

```bash
make check-all   # svelte-check, vitest, vite build, go vet, go test -race, golangci-lint, Linux & Windows static builds
```

## CLI Commands

```bash
kintai verify-config --config config.yaml
kintai verify-db --config config.yaml
kintai serve --config config.yaml
kintai migrate init|sync|verify|cutover|backup --config config.yaml
kintai migrate optimize --legacy kintai-legacy.db --out kintai-native.db
kintai keytab status|rotate [--force] --config config.yaml
kintai healthcheck --url https://127.0.0.1:8443/healthz
kintai version
```
