package gateway

import (
	"net/http"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
)

var environmentName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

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
		Name, Environment, Kind string
		Legacy                  bool
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if !environmentName.MatchString(in.Environment) || in.Name == "" || utf8.RuneCountInString(in.Name) > 48 ||
		strings.ContainsAny(in.Name, "\r\n\t") || (in.Kind != "desktop" && in.Kind != "service") || in.Legacy && in.Kind != "desktop" {
		writeError(w, 400, "Invalid project")
		return
	}
	p := Project{ID: random(16), Name: in.Name, Environment: in.Environment, Enabled: true, Kind: in.Kind, Legacy: in.Legacy}
	token := ""
	if p.Kind == "service" {
		token = "ehs_" + random(32)
		p.digest = hash(token)
	}
	h.mu.Lock()
	if err := h.addProject(p); err != nil {
		h.mu.Unlock()
		writeError(w, 409, "Check name, environment, legacy binding and data directory")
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
	if _, err = tx.Exec("INSERT INTO projects VALUES(?,?,?,?,?,?,?)", p.ID, p.Name, p.Environment, p.Kind, p.Enabled, p.Legacy, p.digest); err != nil {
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
		Enabled, Legacy *bool
		Rotate          bool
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
	if in.Legacy != nil {
		p.Legacy = *in.Legacy
	}
	if p.Legacy && p.Kind != "desktop" || in.Rotate && p.Kind != "service" {
		h.mu.Unlock()
		writeError(w, 400, "Invalid change")
		return
	}
	token := ""
	if in.Rotate {
		token = "ehs_" + random(32)
		p.digest = hash(token)
	}
	_, err := h.db.Exec("UPDATE projects SET enabled=?,legacy=?,token_hash=? WHERE id=?", p.Enabled, p.Legacy, p.digest, p.ID)
	if err == nil {
		h.projects[p.ID] = p
	}
	h.mu.Unlock()
	if err != nil {
		writeError(w, 409, "Check legacy binding")
		return
	}
	writeJSON(w, 200, map[string]any{"project": p, "token": token})
}
