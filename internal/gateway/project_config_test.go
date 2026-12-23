package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func projectFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "projects.yml")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDefaultClients(t *testing.T) {
	cfg := Config{Dir: t.TempDir(), InitialPassword: random(16),
		ProjectsFile: filepath.Join("..", "..", "projects.yml")}
	h, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if len(h.projects) != 4 {
		t.Fatal("unexpected default projects")
	}
	for _, name := range []string{"desktop", "webclient", "platform", "mobile"} {
		p, ok := h.collector(name)
		if !ok || p.ID != name || p.Kind != "client" || !p.Enabled || p.TokenPending || p.Environment != "" {
			t.Fatal("invalid default client", name)
		}
	}
	f := errorFixture{handler: h.Handler(), project: "desktop"}
	f.sample.DeviceID = strings.Repeat("a", 32)
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "v1", "client.json"))
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(string(raw), "1797060720000", fmt.Sprint(time.Now().UnixMilli()), 1)
	post := func(body string, status int) {
		checkDesktopResponse(t, f.request("POST", collectPath, body, ""), status)
	}
	post(body, 204)
	post(strings.Replace(body, "{", "{\"requireAuth\":true,", 1), 401)
	for _, field := range []string{"host", "environment", "deviceId", "projectId", "projectName", "app", "version", "breadcrumbs"} {
		post(strings.Replace(body, "{", fmt.Sprintf("{%q:\"extra\",", field), 1), 400)
	}
	post(strings.Replace(body, "dist-renderer/assets/index-aabbccdd.js", "internal/main.go", 1), 400)
	f.project = "platform"
	post(body, 400)
	f.project = "platform-desktop"
	post(body, 404)
	f.project = "other"
	post(body, 404)
}

func TestUpgradeKeepsOldClientAndServiceIsolated(t *testing.T) {
	cfg := Config{Dir: t.TempDir(), InitialPassword: random(16), Secure: true, ProjectsFile: projectFile(t, "projects:\n  - {name: platform, kind: service, environment: production}\n  - {name: platform-desktop, kind: client, environment: production}\n")}
	h, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var service, client string
	for id, p := range h.projects {
		if p.Kind == "client" {
			client = id
		} else {
			service = id
		}
	}
	admin := localClient{t: t, h: h.Handler()}
	admin.call("POST", "/admin/auth/login", fmt.Sprintf(`{"username":"admin","password":"%s"}`, cfg.InitialPassword), 200)
	token := parseConnection(t, admin.call("PUT", "/admin/projects/"+service, `{"issueToken":true}`, 200)).Token
	admin.call("PUT", "/admin/projects/"+client, `{"enabled":false}`, 200)
	h.Close()
	cfg.ProjectsFile = filepath.Join("..", "..", "projects.yml")
	h, err = Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if p, ok := h.collector("platform"); !ok || p.ID != client || p.Enabled || p.Kind != "client" {
		t.Fatal("lost client or pause state")
	}
	if p, ok := h.collector(service); !ok || p.Kind != "service" || !bytes.Equal(p.digest, hash(token)) {
		t.Fatal("changed existing service")
	}
}

func TestConfiguredProjects(t *testing.T) {
	cfg := Config{Dir: t.TempDir(), Secure: true, InitialPassword: random(16),
		ProjectsFile: projectFile(t, "projects:\n  - {name: worker, kind: service, environment: production}\n  - {name: mobile, kind: client}\n")}
	h, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if h != nil {
			h.Close()
		}
	}()
	admin := localClient{t: t, h: h.Handler()}
	admin.call("POST", "/admin/auth/login", fmt.Sprintf(`{"username":"admin","password":"%s"}`, cfg.InitialPassword), 200)
	var list []Project
	if err := json.Unmarshal([]byte(admin.call("GET", "/admin/projects", "", 200)), &list); err != nil || len(list) != 2 {
		t.Fatal("expected two test projects")
	}
	ids := map[string]string{}
	for _, p := range list {
		ids[p.Name] = p.ID
	}
	id := ids["worker"]
	path := "/admin/projects/" + id
	const claim = `{"issueToken":true}`
	service := localClient{t: t, h: admin.h, project: id, token: random(32)}
	service.call("POST", collectPath, "{}", 401)
	service.call("PUT", path, claim, 401)
	admin.call("PUT", "/admin/projects/"+ids["mobile"], claim, 400)
	admin.call("PUT", path, `{"rotate":true,"issueToken":true}`, 400)
	admin.call("POST", "/admin/users", fmt.Sprintf(`{"username":"reader","project":"%s","password":"reader-for-tests"}`, id), 204)
	reader := localClient{t: t, h: admin.h, project: id}
	reader.call("POST", "/admin/auth/login", `{"username":"reader","password":"reader-for-tests"}`, 200)
	reader.call("PUT", path, claim, 403)
	issued := parseConnection(t, admin.call("PUT", path, claim, 200))
	admin.call("PUT", path, claim, 409)
	if issued.Project.TokenPending || strings.Contains(admin.call("GET", "/admin/projects", "", 200), issued.Token) {
		t.Fatal("unexpected credential exposure")
	}
	body := fmt.Sprintf(`{"eventId":"%032x","occurredAt":%d,"app":{"version":"v1","buildId":"unknown"},"runtime":{"host":"server","process":"service","os":"linux","arch":"amd64"},"error":{"severity":"error","module":"worker","action":"execute","type":"Error","code":"TASK_FAILED","frames":[]},"breadcrumbs":[]}`, 1, time.Now().UnixMilli())
	service.token = issued.Token
	service.call("POST", collectPath, body, 204)
	admin.call("PUT", path, `{"enabled":false}`, 200)
	for _, file := range []string{cfg.ProjectsFile, projectFile(t, "projects: []")} {
		h.Close()
		cfg.ProjectsFile = file
		h, err = Open(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if len(h.projects) != len(ids) {
			t.Fatal("project count changed on restart")
		}
		for name, projectID := range ids {
			if h.projects[projectID].Name != name {
				t.Fatal("project ID changed")
			}
		}
		if p := h.projects[id]; p.Enabled || p.TokenPending || !bytes.Equal(p.digest, hash(issued.Token)) {
			t.Fatal("service settings reset")
		}
		admin.h, service.h, reader.h = h.Handler(), h.Handler(), h.Handler()
		admin.call("PUT", path, claim, 409)
		service.call("POST", collectPath, body, 404)
		if !strings.Contains(reader.call("GET", "/admin/issues", "", 200), `"events":1`) {
			t.Fatal("reader session or issue lost")
		}
	}
	admin.call("PUT", path, `{"enabled":true}`, 200)
	service.call("POST", collectPath, body, 204)
}

func TestProjectConfigValidation(t *testing.T) {
	const valid = "projects:\n  - {name: desktop, kind: client, environment: production}\n"
	for _, body := range []string{
		"", "{}", "projects: null", "projects: [", valid + "---\n" + valid,
		valid + "  - {name: ' desktop ', kind: service, environment: production}",
		valid + "    secret: private-marker", strings.Replace(valid, "client", "server", 1),
		strings.Replace(valid, "production", "Production", 1), strings.Replace(valid, "desktop", "''", 1),
		strings.Replace(valid, "client", "client, token: private-marker", 1),
	} {
		if _, err := readProjects(projectFile(t, body)); err == nil || strings.Contains(err.Error(), "private-marker") {
			t.Fatal("invalid configuration accepted or leaked")
		}
	}
	if _, err := readProjects(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("explicit missing file accepted")
	}
}

func TestProjectConfigUpgrade(t *testing.T) {
	cfg := Config{Dir: t.TempDir(), InitialPassword: random(16), Secure: true}
	h, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if h != nil {
			h.Close()
		}
	}()
	admin := localClient{t: t, h: h.Handler()}
	admin.call("POST", "/admin/auth/login", fmt.Sprintf(`{"username":"admin","password":"%s"}`, cfg.InitialPassword), 200)
	manual := parseConnection(t, admin.call("POST", "/admin/projects", `{"name":"platform","environment":"production","kind":"service"}`, 201))
	admin.call("PUT", "/admin/projects/"+manual.Project.ID, `{"enabled":false}`, 200)
	h.Close()
	const spec = `projects:
  - {name: platform, kind: client, environment: test}
  - {name: platform, kind: client, environment: production}
`
	cfg.ProjectsFile = projectFile(t, spec)
	if h, err = Open(cfg); err == nil {
		t.Fatal("kind change accepted")
	}
	cfg.ProjectsFile = ""
	h, err = Open(cfg)
	if err != nil || len(h.projects) != 1 {
		t.Fatal("partially applied conflicting configuration")
	}
	h.Close()
	cfg.ProjectsFile = projectFile(t, strings.Replace(spec, "client, environment: production", "service, environment: production", 1))
	h, err = Open(cfg)
	if err != nil || len(h.projects) != 2 {
		t.Fatal("upgrade did not add missing project")
	}
	if p := h.projects[manual.Project.ID]; p.Enabled || !bytes.Equal(p.digest, hash(manual.Token)) {
		t.Fatal("existing project changed")
	}
}
