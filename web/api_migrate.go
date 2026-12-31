package web

import (
	"net/http"
	"strconv"

	"github.com/otuschhoff/kintai/auth"
	"github.com/otuschhoff/kintai/db"
	"github.com/otuschhoff/kintai/migrate"
)

func (s *Server) registerMigrateRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/admin/archive/tables", s.guard(auth.RoleAdmin, http.HandlerFunc(s.handleListArchiveTables)))
	mux.Handle("GET /api/v1/admin/archive/tables/{name}", s.guard(auth.RoleAdmin, http.HandlerFunc(s.handleReadArchiveTable)))
	mux.Handle("POST /api/v1/admin/backup", s.guard(auth.RoleAdmin, http.HandlerFunc(s.handleAdminBackup)))
}

func (s *Server) archiveDB() *db.Handle {
	if s.deps.ArchiveDB != nil {
		return s.deps.ArchiveDB
	}
	return s.deps.DB
}

func (s *Server) handleListArchiveTables(w http.ResponseWriter, r *http.Request) {
	tables, err := migrate.ListArchiveTables(r.Context(), s.archiveDB())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tables)
}

func (s *Server) handleReadArchiveTable(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	tbl, err := migrate.ReadArchiveTable(r.Context(), s.archiveDB(), r.PathValue("name"), limit)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tbl)
}

type adminBackupBody struct {
	DestPath string `json:"dest_path"`
}

func (s *Server) handleAdminBackup(w http.ResponseWriter, r *http.Request) {
	var body adminBackupBody
	if err := s.decodeJSON(w, r, &body); err != nil {
		writeDomainError(w, err)
		return
	}
	if err := db.HotBackup(r.Context(), s.archiveDB(), body.DestPath); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"backup_path": body.DestPath})
}
