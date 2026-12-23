package gateway

import (
	"net/http"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/linlay/error-hub-server/internal/platform"
)

var environmentName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

type projectSpec struct {
	Name        string `yaml:"name"`
	Environment string `yaml:"environment"`
	Kind        string `yaml:"kind"`
}

// These four client IDs are stable across deployments. Each deployment has its own Hub.
func fixedClient(name string) bool {
	switch name {
	case "desktop", "webclient", "platform", "mobile":
		return true
	}
	return false
}

func (in *projectSpec) validate() bool {
	in.Name = strings.TrimSpace(in.Name)
	if in.Environment == "" {
		return in.Kind == "client" && fixedClient(in.Name)
	}
	return environmentName.MatchString(in.Environment) && in.Name != "" && utf8.RuneCountInString(in.Name) <= 48 &&
		!strings.ContainsAny(in.Name, "\r\n\t") && (in.Kind == "client" || in.Kind == "service")
}

func (in projectSpec) newProject() Project {
	id := random(16)
	if in.Environment == "" {
		id = in.Name
	}
	return Project{ID: id, Name: in.Name, Environment: in.Environment, Enabled: true, Kind: in.Kind}
}

func (p *Project) issueToken() string {
	token := "ehs_" + random(32)
	p.digest = hash(token)
	p.TokenPending = false
	return token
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
	var in projectSpec
	if !readJSON(w, r, &in) {
		return
	}
	if !in.validate() {
		writeError(w, 400, "Invalid project")
		return
	}
	p := in.newProject()
	token := ""
	if p.Kind == "service" {
		token = p.issueToken()
	}
	h.mu.Lock()
	if err := h.addProject(p, current(r).Username); err != nil {
		h.mu.Unlock()
		writeError(w, 409, "Check name, environment and data directory")
		return
	}
	h.mu.Unlock()
	writeJSON(w, 201, map[string]any{"project": p, "token": token})
}
func (h *Hub) addProject(p Project, actor string) error {
	tx, err := h.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = insertProject(tx, p); err != nil {
		return err
	}
	if err = platform.Audit(tx, actor, "project.created", "project", p.ID, p.Kind); err != nil {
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
		Enabled    *bool
		Rotate     bool
		IssueToken bool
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
	previous := p.Enabled
	if in.Enabled != nil {
		p.Enabled = *in.Enabled
	}
	if (in.Rotate || in.IssueToken) && (p.Kind != "service" || in.Rotate && in.IssueToken) {
		h.mu.Unlock()
		writeError(w, 400, "Invalid change")
		return
	}
	if in.IssueToken && !p.TokenPending {
		h.mu.Unlock()
		writeError(w, 409, "Token already issued")
		return
	}
	token := ""
	if in.Rotate || in.IssueToken {
		token = p.issueToken()
	}
	var err error
	if previous != p.Enabled || token != "" {
		err = h.saveProject(r, p, previous, in.IssueToken, token != "")
	}
	if err == nil {
		h.projects[p.ID] = p
	}
	h.mu.Unlock()
	if err != nil {
		storageFailure(w)
		return
	}
	writeJSON(w, 200, map[string]any{"project": p, "token": token})
}

func (h *Hub) saveProject(r *http.Request, p Project, previous, first, tokenChanged bool) error {
	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("UPDATE projects SET enabled=?,token_hash=? WHERE id=?", p.Enabled, p.digest, p.ID); err != nil {
		return err
	}
	audit := func(action string) error { return platform.Audit(tx, current(r).Username, action, "project", p.ID, "") }
	if previous != p.Enabled {
		action := "project.paused"
		if p.Enabled {
			action = "project.resumed"
		}
		if err = audit(action); err != nil {
			return err
		}
	}
	if tokenChanged {
		action := "token.rotated"
		if first {
			action = "token.issued"
		}
		if err = audit(action); err != nil {
			return err
		}
	}
	return tx.Commit()
}
