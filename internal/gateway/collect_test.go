package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/linlay/error-hub-server/internal/desktoperrors"
)

func TestIdentityIsolation(t *testing.T) {
	f := newErrorFixture(t)
	p := Project{ID: random(16), Name: "zenmind-desktop", Brand: "zenmind", Environment: "dev", Kind: "client", Enabled: true}
	if err := f.hub.addProject(p); err != nil {
		t.Fatal(err)
	}
	f.project = p.ID
	f.server = f.hub.projects[p.ID].gateway
	f.server.reportNow = func() time.Time { return f.now }
	named := func(r *http.Request) {
		r.Header.Del("X-Project-ID")
		r.Header.Set("X-Project-Name", p.Name)
		r.Header.Set("X-Environment", p.Environment)
	}
	post := func(id int, value string) {
		body := strings.Replace(sampleReport, f.sample.EventID, fmt.Sprintf("%032x", id), 1)
		body = strings.Replace(body, "{", `{"userId":`+value+",", 1)
		checkDesktopResponse(t, f.request("POST", collectPath, body, "", named), 204)
	}
	for _, modify := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("X-Device-ID") },
		func(r *http.Request) { r.Header.Add("X-Device-ID", f.sample.DeviceID) },
		func(r *http.Request) { r.Header.Set("X-User-Id", "spoofed") },
	} {
		checkDesktopResponse(t, f.request("POST", collectPath, sampleReport, "", named, modify), 400)
	}
	checkDesktopResponse(t, f.request("POST", collectPath, sampleReport, "", named, func(r *http.Request) { r.Header.Set("Authorization", "Bearer invalid") }), 400)
	if f.page(t, "").Total != 0 {
		t.Fatal("invalid event stored")
	}
	for i, value := range []string{`"bad@email"`, `"app"`, `null`, `42`, `{}`, `"` + strings.Repeat("a", 129) + `"`} {
		post(100+i, value)
	}
	for i := 1; i <= 23; i++ {
		if i == 2 {
			post(i, `"user-b"`)
		} else {
			post(i, `"user-a"`)
		}
	}
	post(2, `"user-a"`)
	page := f.page(t, "?host=desktop&attribution=associated")
	if page.Total != 1 || page.Summary.Accounts != 2 || page.Summary.Events != 23 || page.Items[0].Associated != 23 ||
		f.page(t, "?attribution=anonymous").Summary.Events != 6 {
		t.Fatal(page)
	}
	id := page.Items[0].ID
	path := issuesPath + "/" + id
	var impact desktoperrors.AccountPage
	for i := 1; i <= 2; i++ {
		raw := checkDesktopResponse(t, f.request("GET", fmt.Sprintf("%s/accounts?pageSize=1&page=%d&attribution=associated", path, i), "", "admin"), 200)
		if json.Unmarshal([]byte(raw), &impact) != nil || impact.Total != 2 || len(impact.Items) != 1 {
			t.Fatal(raw)
		}
		a := impact.Items[0]
		if a.Subject == "user-b" && a.Events != 1 || a.Subject == "user-a" && a.Events != 22 || f.page(t, "?accountRef="+a.Ref).Summary.Events != a.Events {
			t.Fatal(a)
		}
	}
	detail := f.detail(t, id)
	if len(detail.Events) != 20 || detail.Events[0].Account == nil || detail.Events[0].Account.Subject != "user-a" {
		t.Fatal("missing associated detail")
	}
	if _, err := f.hub.db.Exec("INSERT INTO accounts VALUES(?,?,?)", "reader", []byte("unused"), f.project); err != nil {
		t.Fatal(err)
	}
	if _, err := f.hub.db.Exec("INSERT INTO sessions VALUES(?,?,?)", hash("reader"), "reader", time.Now().Unix()+3600); err != nil {
		t.Fatal(err)
	}
	raw := checkDesktopResponse(t, f.request("GET", path, "", "reader"), 200)
	if strings.Contains(raw, "user-a") || strings.Contains(raw, `"account":`) || !strings.Contains(raw, `"attribution":"associated"`) {
		t.Fatal("wrong reader projection")
	}
	for _, url := range []string{path + "/accounts", path + "?accountRef=" + impact.Items[0].Ref, issuesPath + "?accountRef=" + impact.Items[0].Ref} {
		checkDesktopResponse(t, f.request("GET", url, "", "reader"), 403)
	}
	search := func(role string, status int) string {
		return checkDesktopResponse(t, f.request("POST", "/admin/report-accounts/search", `{"search":"User-b"}`, role), status)
	}
	search("reader", 403)
	if hits := search("admin", 200); !strings.Contains(hits, "user-b") || strings.Contains(hits, "user-a") {
		t.Fatal(hits)
	}
	f.now = f.now.Add(31 * 24 * time.Hour)
	if strings.TrimSpace(search("admin", 200)) != "[]" {
		t.Fatal("orphan account")
	}
	if f.page(t, "").Total != 0 {
		t.Fatal("expiry")
	}
	raw = checkDesktopResponse(t, f.request("GET", "/admin/stats/daily", "", "reader"), 200)
	if !strings.Contains(raw, `"associated":23`) || strings.Contains(raw, "user-") {
		t.Fatal(raw)
	}
}
