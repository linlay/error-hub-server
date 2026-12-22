package gateway

import (
	"net/http"
	"sort"

	"github.com/go-chi/chi/v5"
)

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
		return projects[i].Name < projects[j].Name
	})
	writeJSON(w, 200, projects)
}
func (h *Hub) updateProject(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	var in struct {
		Enabled *bool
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
	if in.Enabled == nil {
		h.mu.Unlock()
		writeError(w, 400, "Missing enabled")
		return
	}
	p.Enabled = *in.Enabled
	_, err := h.db.Exec("UPDATE projects SET enabled=? WHERE id=?", p.Enabled, p.ID)
	if err == nil {
		h.projects[p.ID] = p
	}
	h.mu.Unlock()
	if err != nil {
		writeError(w, 409, "Project update failed")
		return
	}
	writeJSON(w, 200, map[string]any{"project": p})
}
