# Legacy Schema & Architecture Improvement Recommendations

During clean-room implementation against the legacy relational schema, the following non-breaking improvement candidates were observed for future post-cutover SQLite schema modernization (Phase 11+):

1. **Integer Employee Numbers (`PENR`):** Legacy tables store `PENR` as `REAL`/`FLOAT` (`BUPENR`, `BZPENR`, `URPENR`, `WBPENR`, `ANPENR`, `AZGPENR`). `kintai` converts cleanly at the `store` boundary; post-cutover SQLite schemas can normalize all employee keys to `INTEGER`.
2. **ISO-8601 Calendar Dates (`PERSONENKALENDER.PKDATUM`):** Stored as 8-character `yyyyMMdd` strings instead of ISO `YYYY-MM-DD` dates. Post-cutover migrations can standardize on `YYYY-MM-DD` with composite primary-key indexes.
3. **Explicit Foreign Keys & Audit Columns:** Legacy workflow child tables (`BUCHUNGSANTRAEGETAG`, `BUCHUNGSANTRAEGEPAUSE`, `ANTRAGBEARBEITUNGHISTORY`) lack enforced foreign-key constraints and uniform UTC `created_at`/`updated_at` timestamps.
4. **Fixed-Point Leave Columns (`URLAUB`):** Legacy `URLAUB` columns (`URRVJ`, `URVG`, `URKO`, `URAN`, `URVERFR`, `URGE`, `URGP`, `URREST`) use `REAL` (IEEE-754 single-precision float). `kintai` performs all math in exact `int64` `CentiDays`; post-cutover SQLite tables can store `INTEGER` `centi_days` natively.
5. **Working-Hours Act (`AZG`) Thresholds:** Populate explicit statutory daily/weekly/rest thresholds in configuration rather than relying on empty legacy `EINSTELLUNGEN` `AZG` keys.
