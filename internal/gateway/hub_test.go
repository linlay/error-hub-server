package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type localClient struct {
	t              *testing.T
	h              http.Handler
	session        *http.Cookie
	project, token string
}

func (c *localClient) call(method, url, body string, want int) string {
	c.t.Helper()
	r := httptest.NewRequest(method, "https://hub.example"+url, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if c.session != nil {
		r.AddCookie(c.session)
	}
	if c.project != "" {
		r.Header.Set("X-Project-ID", c.project)
		if url == collectPath {
			r.Header.Set("X-Instance-ID", strings.Repeat("a", 32))
		}
	}
	if c.token != "" {
		r.Header.Set("Authorization", "Bearer "+c.token)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	if w.Code != want {
		c.t.Fatalf("%s %s: got %d want %d", method, url, w.Code, want)
	}
	for _, cookie := range w.Result().Cookies() {
		if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
			c.t.Fatal("unexpected session flags")
		}
		c.session = cookie
	}
	return w.Body.String()
}

type connection struct {
	Project Project
	Token   string
}

func parseConnection(t *testing.T, body string) connection {
	t.Helper()
	var result connection
	if err := json.Unmarshal([]byte(body), &result); err != nil || result.Project.ID == "" || !strings.HasPrefix(result.Token, "ehs_") {
		t.Fatal("invalid response")
	}
	return result
}

func TestPasswordLimits(t *testing.T) {
	for _, tc := range []struct {
		password string
		valid    bool
	}{
		{"1234567", false},
		{"12345678", true},
		{"一二三四五六七", false},
		{"一二三四五六七八", true},
		{strings.Repeat("中", 24), true},
		{strings.Repeat("中", 24) + "a", false},
	} {
		if validPassword(tc.password) != tc.valid {
			t.Errorf("unexpected result for %q", tc.password)
		}
	}
}

func TestPasswordChangeFromLegacyAccount(t *testing.T) {
	hub, err := Open(Config{Dir: t.TempDir(), Secure: true, InitialPassword: "12345678"})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	// This four-character password met the previous 12-byte minimum.
	legacy, err := bcrypt.GenerateFromPassword([]byte("一二三四"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hub.db.Exec("UPDATE accounts SET password=? WHERE username='admin'", legacy); err != nil {
		t.Fatal(err)
	}
	client := localClient{t: t, h: hub.Handler()}
	client.call("POST", "/admin/auth/login", `{"username":"admin","password":"一二三四"}`, 200)
	client.call("PUT", "/admin/auth/password", `{"old":"一二三四","new":"1234567"}`, 400)
	client.call("PUT", "/admin/auth/password", `{"old":"一二三四","new":"abcdefgh"}`, 204)
	client.call("POST", "/admin/auth/login", `{"username":"admin","password":"abcdefgh"}`, 200)
}

func TestHubFullLifecycle(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Dir: dir, Secure: true, AllowedHosts: []string{"hub.example"}}
	hub, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if hub != nil {
			hub.Close()
		}
	}()
	path := filepath.Join(dir, "initial-password.txt")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("initial password permissions")
	}
	initial, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	admin := localClient{t: t, h: hub.Handler()}
	login := fmt.Sprintf(`{"username":"admin","password":"%s"}`, strings.TrimSpace(string(initial)))
	admin.call("GET", "/admin/projects", "", 401)
	admin.call("POST", "/admin/auth/login", login, 200)
	create := func(env string) connection {
		body := fmt.Sprintf(`{"name":"gateway","environment":"%s","kind":"service"}`, env)
		c := parseConnection(t, admin.call("POST", "/admin/projects", body, 201))
		admin.call("POST", "/admin/projects", body, 409)
		return c
	}
	prod, dev := create("production"), create("development")
	for _, c := range []connection{prod, dev} {
		if strings.Contains(admin.call("GET", "/admin/projects", "", 200), c.Token) {
			t.Fatal("token re-exposed")
		}
	}
	svc := localClient{t: t, h: admin.h, project: prod.Project.ID}
	body := fmt.Sprintf(`{"eventId":"%032x","occurredAt":%d,"app":{"version":"v7-rc1","buildId":"unknown"},"runtime":{"host":"server","process":"service","os":"linux","arch":"amd64"},"error":{"severity":"fatal","module":"gateway","action":"execute","type":"IOError","code":"READ_ERROR","message":"Bearer private_example","frames":[{"file":"internal/worker.go","line":20,"column":3}]},"breadcrumbs":[]}`, 12, time.Now().UnixMilli())
	const events = "/api/v1/events"
	svc.call("POST", events, body, 401)
	svc.token = dev.Token
	svc.call("POST", events, body, 401)
	svc.token = prod.Token
	svc.call("POST", events, strings.Replace(body, `"server"`, `"desktop"`, 1), 400)
	svc.call("POST", events, strings.Replace(body, `"os"`, `"platform"`, 1), 400)
	svc.call("POST", events, strings.Replace(body, `"eventId"`, `"instanceId":"fake","eventId"`, 1), 400)
	svc.call("POST", events, strings.Replace(body, "worker.go", "../worker.go", 1), 400)
	svc.call("POST", events, body, 204)
	svc.call("POST", events, body, 204)
	svc.call("GET", "/admin/projects", "", 401)
	admin.project = prod.Project.ID
	var page struct {
		Items   []struct{ ID string }
		Summary struct{ Events int }
	}
	if err := json.Unmarshal([]byte(admin.call("GET", "/admin/issues?version=v7-rc1&os=linux&module=gateway", "", 200)), &page); err != nil || page.Summary.Events != 1 || len(page.Items) != 1 {
		t.Fatal("service deduplication or filters failed")
	}
	issue := "/admin/issues/" + page.Items[0].ID
	detail := admin.call("GET", issue, "", 200)
	if strings.Contains(detail, "private_example") || !strings.Contains(detail, "[redacted]") || !strings.Contains(detail, "worker.go") {
		t.Fatal("unexpected service detail")
	}
	if !strings.Contains(admin.call("GET", "/admin/stats/daily", "", 200), `"total":1,"fatal":1`) {
		t.Fatal("bad trend")
	}
	admin.project = dev.Project.ID
	admin.call("GET", issue, "", 404)
	if !strings.Contains(admin.call("GET", "/admin/issues", "", 200), `"total":0`) {
		t.Fatal("project leakage")
	}
	svc.project = dev.Project.ID
	svc.token = dev.Token
	svc.call("POST", events, body, 204)
	svc.project = prod.Project.ID
	svc.token = prod.Token
	path = "/admin/projects/" + prod.Project.ID
	rotated := parseConnection(t, admin.call("PUT", path, `{"rotate":true}`, 200))
	svc.call("POST", events, body, 401)
	svc.token = rotated.Token
	svc.call("POST", events, body, 204)
	admin.call("PUT", path, `{"enabled":false}`, 200)
	svc.call("POST", events, body, 404)
	admin.call("PUT", path, `{"enabled":true}`, 200)
	admin.call("POST", "/admin/users", fmt.Sprintf(`{"username":"reader","project":"%s","password":"reader-for-tests"}`, prod.Project.ID), 204)
	read := localClient{t: t, h: admin.h, project: prod.Project.ID}
	read.call("POST", "/admin/auth/login", `{"username":"reader","password":"reader-for-tests"}`, 200)
	read.call("GET", issue, "", 200)
	read.call("PUT", issue, `{"status":"resolved"}`, 403)
	read.call("POST", "/admin/projects", "{}", 403)
	read.call("GET", "/admin/users", "", 403)
	read.project = dev.Project.ID
	read.call("GET", issue, "", 403)
	read.call("GET", issue+"/history", "", 403)
	read.call("GET", "/admin/stats/daily", "", 403)
	if strings.Contains(read.call("GET", "/admin/projects", "", 200), dev.Project.ID) {
		t.Fatal("other project visible")
	}
	admin.call("DELETE", "/admin/users/reader", "", 204)
	read.call("GET", "/admin/auth/me", "", 401)
	other := localClient{t: t, h: admin.h}
	other.call("POST", "/admin/auth/login", login, 200)
	admin.call("PUT", "/admin/auth/password", fmt.Sprintf(`{"old":"%s","new":"second-password"}`, strings.TrimSpace(string(initial))), 204)
	other.call("GET", "/admin/auth/me", "", 401)
	hub.Close()
	hub, err = Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	admin.h = hub.Handler()
	svc.h = admin.h
	admin.call("POST", "/admin/auth/login", login, 401)
	admin.call("POST", "/admin/auth/login", `{"username":"admin","password":"second-password"}`, 200)
	admin.project = prod.Project.ID
	admin.call("GET", issue, "", 200)
	svc.call("POST", events, body, 204)
}

func TestOnlyV1(t *testing.T) {
	f := newErrorFixture(t)
	for _, path := range []string{"/api/report/errors", "/api/v1/projects/" + f.project + "/events"} {
		if rec := f.request("POST", path, sampleReport, ""); rec.Code != 404 {
			t.Fatal(path, rec.Code)
		}
	}
}
