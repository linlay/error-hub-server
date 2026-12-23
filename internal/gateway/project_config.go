package gateway

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"

	"go.yaml.in/yaml/v3"
)

func readProjects(path string) ([]projectSpec, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open projects file: %w", err)
	}
	defer f.Close()
	var cfg struct {
		Projects []projectSpec `yaml:"projects"`
	}
	decoder := yaml.NewDecoder(f)
	decoder.KnownFields(true)
	// YAML errors may include values from accidentally pasted credentials.
	if decoder.Decode(&cfg) != nil || cfg.Projects == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid projects file: expected one YAML document with a projects list (name, environment, kind)")
	}
	seen := make(map[[2]string]bool)
	for i := range cfg.Projects {
		p := &cfg.Projects[i]
		if !p.validate() {
			return nil, fmt.Errorf("invalid project at entry %d", i+1)
		}
		key := [2]string{p.Name, p.Environment}
		if seen[key] {
			return nil, fmt.Errorf("duplicate project at entry %d", i+1)
		}
		seen[key] = true
	}
	return cfg.Projects, nil
}

func insertProject(tx *sql.Tx, p Project) error {
	_, err := tx.Exec("INSERT INTO projects(id,name,environment,kind,enabled,token_hash) VALUES(?,?,?,?,?,?)",
		p.ID, p.Name, p.Environment, p.Kind, p.Enabled, p.digest)
	return err
}

// Keep existing storage IDs, access grants, pause state and service credentials.
func (h *Hub) ensureProjects(projects []projectSpec) error {
	if len(projects) == 0 {
		return nil
	}
	tx, err := h.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, spec := range projects {
		var kind string
		err := tx.QueryRow("SELECT kind FROM projects WHERE name=? AND environment=?", spec.Name, spec.Environment).Scan(&kind)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if spec.Environment == "" {
				// Adopt the previous default client without moving its database.
				// An existing "platform" service keeps its own ID and token.
				previous := spec.Name
				if previous == "platform" {
					previous = "platform-desktop"
				}
				result, err := tx.Exec("UPDATE projects SET name=?, environment='' WHERE name=? AND kind='client' AND environment='production'", spec.Name, previous)
				if err != nil {
					return err
				}
				n, err := result.RowsAffected()
				if err != nil {
					return err
				}
				if n == 1 {
					continue
				}
			}
			if err := insertProject(tx, spec.newProject()); err != nil {
				return fmt.Errorf("create project at entry %d: %w", i+1, err)
			}
		case err != nil:
			return err
		case kind != spec.Kind:
			return fmt.Errorf("project kind conflicts with existing project at entry %d", i+1)
		}
	}
	return tx.Commit()
}
