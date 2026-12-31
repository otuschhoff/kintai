# Windows Service Deployment Notes

`kintai.exe` is a static `CGO_ENABLED=0` Windows binary (`make build-windows`).

## Recommended Setup
1. Provision a dedicated gMSA or least-privilege Active Directory service account with:
   - Read/write grants scoped strictly to the time-attendance database (never `sysadmin`).
   - Registered HTTP SPN (`HTTP/kintai.corp.example.com`) if Kerberos SPNEGO is enabled.
2. Place `kintai.exe` in `C:\Program Files\kintai\` and `config.yaml` in `C:\ProgramData\kintai\config.yaml` (ACL restricted to `SYSTEM` and the service account).
3. Keep `server.read_only: true` during initial validation, then set `server.read_only: false` once parallel validation is complete.
4. Register as a Windows Service (e.g., via `sc.exe` or a service wrapper) executing:
   `C:\Program Files\kintai\kintai.exe serve --config C:\ProgramData\kintai\config.yaml`
