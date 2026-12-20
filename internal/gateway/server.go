// Package gateway serves the Error Hub console and project-scoped collectors.
package gateway

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/linlay/error-hub-server/internal/desktoperrors"
	"github.com/linlay/error-hub-server/internal/errormaps"
)

type Config struct {
	Dir, MapsDir, InitialPassword string
	Proxies                       []string
	Secure                        bool
	UI                            fs.FS
}
type Gateway struct {
	desktopErrors      *desktoperrors.Store
	reportLimit        reportLimiter
	reportNow          func() time.Time
	proxies            []string
	resolveErrorFrames func(context.Context, []errormaps.Frame) []errormaps.Location
}
type Project struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Environment string `json:"environment"`
	Kind        string `json:"kind"`
	Enabled     bool   `json:"enabled"`
	Legacy      bool   `json:"legacy"`
	digest      []byte
	gateway     *Gateway
}
type Hub struct {
	cfg      Config
	db       *sql.DB
	mu       sync.RWMutex
	projects map[string]Project

	loginLimit loginLimiter
}

func Open(cfg Config) (*Hub, error) {
	for _, v := range cfg.Proxies {
		if _, e := netip.ParsePrefix(v); e != nil {
			return nil, fmt.Errorf("invalid trusted proxy: %w", e)
		}
	}
	if cfg.MapsDir != "" && !filepath.IsAbs(cfg.MapsDir) {
		return nil, errors.New("maps directory must be absolute")
	}
	if cfg.Dir == "" {
		return nil, errors.New("data directory required")
	}
	if err := os.MkdirAll(cfg.Dir, 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(cfg.Dir, "catalog.sqlite"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	h := &Hub{db: db, cfg: cfg, projects: map[string]Project{}}
	h.cfg.InitialPassword = ""

	if err := h.init(cfg.InitialPassword); err != nil {
		h.Close()
		return nil, err
	}
	return h, nil
}
func (h *Hub) init(password string) error {
	_, err := h.db.Exec(`PRAGMA busy_timeout=5000;
 CREATE TABLE IF NOT EXISTS accounts(username TEXT PRIMARY KEY, password BLOB NOT NULL, project TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS sessions(digest BLOB PRIMARY KEY, username TEXT NOT NULL, expires INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS projects(id TEXT PRIMARY KEY, name TEXT NOT NULL, environment TEXT NOT NULL, kind TEXT NOT NULL,
 enabled INTEGER NOT NULL, legacy INTEGER NOT NULL, token_hash BLOB, UNIQUE(name,environment));
 CREATE UNIQUE INDEX IF NOT EXISTS one_legacy ON projects(legacy) WHERE legacy=1;`)
	if err != nil {
		return err
	}
	if err = h.bootstrap(password); err != nil {
		return err
	}
	rows, err := h.db.Query("SELECT id,name,environment,kind,enabled,legacy,token_hash FROM projects")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var p Project
		if err = rows.Scan(&p.ID, &p.Name, &p.Environment, &p.Kind, &p.Enabled, &p.Legacy, &p.digest); err != nil {
			return err
		}
		if err = h.attach(&p); err != nil {
			return err
		}
		h.projects[p.ID] = p
	}
	return rows.Err()
}
func (h *Hub) attach(p *Project) error {
	if id, err := hex.DecodeString(p.ID); err != nil || len(id) != 16 {
		return errors.New("invalid project id")
	}
	s, err := desktoperrors.OpenProject(context.Background(), filepath.Join(h.cfg.Dir, p.ID+".sqlite"), p.Kind == "service")
	if err != nil {
		return err
	}
	g := &Gateway{desktopErrors: s, proxies: h.cfg.Proxies, reportNow: time.Now}
	if p.Kind == "desktop" && h.cfg.MapsDir != "" {
		g.resolveErrorFrames = errormaps.New(filepath.Join(h.cfg.MapsDir, p.ID)).Resolve
	}
	p.gateway = g
	return nil
}
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range h.projects {
		p.gateway.desktopErrors.Close()
	}
	h.db.Close()
}
func (h *Hub) Clean(ctx context.Context, now time.Time) error {
	h.mu.RLock()
	var stores []*desktoperrors.Store
	for _, p := range h.projects {
		stores = append(stores, p.gateway.desktopErrors)
	}
	h.mu.RUnlock()
	for _, s := range stores {
		if err := s.Clean(ctx, now); err != nil {
			return err
		}
	}
	_, err := h.db.ExecContext(ctx, "DELETE FROM sessions WHERE expires<=?", now.Unix())
	return err
}
func random(n int) string  { b := make([]byte, n); _, _ = rand.Read(b); return hex.EncodeToString(b) }
func hash(s string) []byte { v := sha256.Sum256([]byte(s)); return v[:] }
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]) != "application/json" {
		writeError(w, 415, "JSON required")
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		writeError(w, 400, "Invalid input")
		return false
	}
	return true
}
func (h *Hub) Handler() http.Handler {
	r := chi.NewRouter()
	cross := http.NewCrossOriginProtection()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'")
			if (r.URL.Path == "/admin" || strings.HasPrefix(r.URL.Path, "/admin/")) && cross.Check(r) != nil {
				writeError(w, 403, "Same origin required")
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if h.db.PingContext(r.Context()) != nil {
			writeError(w, 503, "Storage unavailable")
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	for _, path := range []string{desktopErrorPath, "/api/v1/events", "/api/v1/projects/{project}/events"} {
		r.Post(path, h.collect)
	}
	r.Post("/admin/auth/login", h.login)
	r.Group(func(r chi.Router) {
		r.Use(h.auth)
		r.Get("/admin/auth/me", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, current(r)) })
		r.Post("/admin/auth/logout", h.logout)
		r.Put("/admin/auth/password", h.password)
		r.Get("/admin/projects", h.listProjects)
		r.Post("/admin/projects", h.createProject)
		r.Put("/admin/projects/{project}", h.updateProject)
		r.Get("/admin/users", h.accounts)
		r.Post("/admin/users", h.accounts)
		r.Delete("/admin/users/{username}", h.accounts)
		for _, base := range []string{"/admin/issues", "/admin/desktop-errors"} {
			r.Get(base, h.issues)
			r.Get(base+"/{id}", h.issues)
			r.Put(base+"/{id}", h.issues)
		}
		r.Get("/admin/issues/{id}/history", h.issues)
		r.Get("/admin/stats/daily", h.issues)
	})
	if h.cfg.UI != nil {
		files := http.FileServerFS(h.cfg.UI)
		r.Get("/", files.ServeHTTP)
		r.Get("/assets/*", files.ServeHTTP)
	}
	return r
}
func (h *Hub) lookup(id string, legacy bool) (Project, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if legacy {
		for _, p := range h.projects {
			if p.Legacy {
				return p, true
			}
		}
		return Project{}, false
	}
	p, ok := h.projects[id]
	return p, ok
}
func (h *Hub) collect(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "project")
	if id == "" {
		id = r.Header.Get("X-Project-ID")
	}
	legacy := r.URL.Path == desktopErrorPath
	p, ok := h.lookup(id, legacy)
	if !ok || !p.Enabled {
		writeError(w, 404, "Collector not available")
		return
	}
	g := p.gateway
	if p.Kind == "desktop" {
		g.reportDesktopError(w, r)
		return
	}
	if !g.allowReport(w, r) {
		return
	}
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") || subtle.ConstantTimeCompare(hash(strings.TrimPrefix(auth, "Bearer ")), p.digest) != 1 {
		writeError(w, 401, "Invalid project token")
		return
	}
	body, ok := desktopBody(w, r, desktoperrors.MaxBytes)
	if !ok {
		return
	}
	if err := g.desktopErrors.RecordService(r.Context(), body, g.reportNow()); err != nil {
		desktopErrorsFailure(w, err)
		return
	}
	w.WriteHeader(204)
}
func (h *Hub) issues(w http.ResponseWriter, r *http.Request) {
	id := r.Header.Get("X-Project-ID")
	p, ok := h.lookup(id, id == "" && strings.HasPrefix(r.URL.Path, "/admin/desktop-errors"))
	u := current(r)
	if !ok || u.Project != "" && u.Project != p.ID {
		writeError(w, 403, "Project access denied")
		return
	}
	if r.Method == http.MethodPut && u.Project != "" {
		writeError(w, 403, "Read only")
		return
	}
	g := p.gateway
	if !g.desktopErrorsAvailable(w) {
		return
	}
	if chi.RouteContext(r.Context()).RoutePattern() == "/admin/issues/{id}/history" || r.URL.Path == "/admin/stats/daily" {
		var v any
		var err error
		if r.URL.Path == "/admin/stats/daily" {
			v, err = g.desktopErrors.DailyStats(r.Context(), g.reportNow())
		} else {
			v, err = g.desktopErrors.History(r.Context(), chi.URLParam(r, "id"))
		}
		if err != nil {
			desktopErrorsFailure(w, err)
			return
		}
		writeJSON(w, 200, v)
		return
	}
	g.adminDesktopErrors(w, r)
}
