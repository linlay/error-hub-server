package gateway

import (
	"database/sql"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/linlay/error-hub-server/internal/desktoperrors"
)

var environmentName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

func validProjectBrand(kind, brand string) bool {
	return kind == "service" && brand == "" || kind == "client" && desktoperrors.ValidBrand(brand)
}

func (h *Hub) collectorProject(r *http.Request, body *desktoperrors.Envelope) (Project, int) {
	headers := r.Header
	ids, names, envs := headers.Values("X-Project-ID"), headers.Values("X-Project-Name"), headers.Values("X-Environment")
	var id, brand string
	if len(ids) != 0 {
		if len(ids) != 1 || ids[0] == "" || strings.Contains(ids[0], ",") || len(names)+len(envs) != 0 {
			return Project{}, 400
		}
		id = ids[0]
	} else {
		if len(names) != 1 || !validClaim(names[0]) || strings.Contains(names[0], ",") || utf8.RuneCountInString(names[0]) > 48 ||
			len(envs) != 1 || !environmentName.MatchString(envs[0]) || len(headers.Values("Authorization")) != 0 {
			return Project{}, 400
		}
		brand = body.App.Brand
		if !desktoperrors.ValidBrand(brand) {
			return Project{}, 400
		}
		err := h.db.QueryRowContext(r.Context(), "SELECT id FROM projects WHERE brand=? AND name=? AND environment=? AND enabled=1 AND kind='client'", brand, names[0], envs[0]).Scan(&id)
		if err == sql.ErrNoRows {
			return Project{}, 404
		}
		if err != nil {
			return Project{}, 503
		}
	}
	p, ok := h.lookup(id)
	if !ok || !p.Enabled || (len(ids) == 0 && (p.Kind != "client" || p.Brand != brand || p.Name != names[0] || p.Environment != envs[0])) {
		return Project{}, 404
	}
	if len(ids) != 0 && desktoperrors.ProjectSource(p.Kind, p.Name).DesktopSource() {
		return Project{}, 400
	}
	return p, 0
}

func (h *Hub) listProjects(w http.ResponseWriter, r *http.Request) {
	u := current(r)
	projects := []Project{}
	h.mu.RLock()
	for _, p := range h.projects {
		if u.Project == "" || p.ID == u.Project {
			projects = append(projects, p)
		}
	}
	h.mu.RUnlock()
	sort.Slice(projects, func(i, j int) bool {
		if projects[i].Brand != projects[j].Brand {
			return projects[i].Brand < projects[j].Brand
		}
		if projects[i].Name == projects[j].Name {
			return projects[i].Environment < projects[j].Environment
		}
		return projects[i].Name < projects[j].Name
	})
	writeJSON(w, 200, projects)
}
func (h *Hub) createProject(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	var in struct {
		Name, Environment, Kind, Brand string
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if !environmentName.MatchString(in.Environment) || in.Name == "" || utf8.RuneCountInString(in.Name) > 48 ||
		strings.ContainsAny(in.Name, "\r\n\t") || !validProjectBrand(in.Kind, in.Brand) {
		writeError(w, 400, "Invalid project")
		return
	}
	p := Project{ID: random(16), Name: in.Name, Brand: in.Brand, Environment: in.Environment, Enabled: true, Kind: in.Kind}
	token := ""
	if p.Kind == "service" {
		token = "ehs_" + random(32)
		p.digest = hash(token)
	}
	h.mu.Lock()
	if err := h.addProject(p); err != nil {
		h.mu.Unlock()
		writeError(w, 409, "Check brand, name, environment and data directory")
		return
	}
	h.mu.Unlock()
	writeJSON(w, 201, map[string]any{"project": p, "token": token})
}
func (h *Hub) addProject(p Project) error {
	tx, err := h.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("INSERT INTO projects VALUES(?,?,?,?,?,?,?)", p.ID, p.Name, p.Environment, p.Kind, p.Enabled, p.digest, p.Brand); err != nil {
		return err
	}
	if err = h.attach(&p); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		p.gateway.desktopErrors.Close()
		return err
	}
	h.projects[p.ID] = p
	return nil
}
func (h *Hub) updateProject(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	var in struct {
		Enabled *bool
		Rotate  bool
	}
	if !readJSON(w, r, &in) {
		return
	}
	h.mu.Lock()
	p, ok := h.projects[chi.URLParam(r, "project")]
	if !ok {
		h.mu.Unlock()
		writeError(w, 404, "Project not found")
		return
	}
	if in.Enabled != nil {
		p.Enabled = *in.Enabled
	}
	if in.Rotate && p.Kind != "service" {
		h.mu.Unlock()
		writeError(w, 400, "Invalid change")
		return
	}
	token := ""
	if in.Rotate {
		token = "ehs_" + random(32)
		p.digest = hash(token)
	}
	_, err := h.db.Exec("UPDATE projects SET enabled=?,token_hash=? WHERE id=?", p.Enabled, p.digest, p.ID)
	if err == nil {
		h.projects[p.ID] = p
	}
	h.mu.Unlock()
	if err != nil {
		writeError(w, 409, "Project update failed")
		return
	}
	writeJSON(w, 200, map[string]any{"project": p, "token": token})
}
