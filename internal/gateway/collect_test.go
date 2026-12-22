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
	post := func(id int, value string, status int) {
		body := strings.Replace(sampleReport, f.sample.EventID, fmt.Sprintf("%032x", id), 1)
		body = strings.Replace(body, "{", `{"userId":`+value+",", 1)
		checkDesktopResponse(t, f.request("POST", collectPath, body, ""), status)
	}
	for _, modify := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("X-Device-ID") },
		func(r *http.Request) { r.Header.Add("X-Device-ID", f.sample.DeviceID) },
		func(r *http.Request) { r.Header.Set("X-User-Id", "spoofed") },
	} {
		checkDesktopResponse(t, f.request("POST", collectPath, sampleReport, "", modify), 400)
	}
	checkDesktopResponse(t, f.request("POST", collectPath, sampleReport, "", func(r *http.Request) { r.Header.Set("Authorization", "Bearer invalid") }), 400)
	if f.page(t, "").Total != 0 {
		t.Fatal("invalid event stored")
	}
	for i, value := range []string{`"bad@email"`, `"app"`, `null`, `42`, `{}`, `"` + strings.Repeat("a", 129) + `"`} {
		post(100+i, value, 400)
	}
	for i := 1; i <= 23; i++ {
		if i == 2 {
			post(i, `"user-b"`, 204)
		} else {
			post(i, `"user-a","username":"示例姓名"`, 204)
		}
	}
	post(2, `"user-a"`, 204)
	page := f.page(t, "?host=desktop&attribution=associated")
	if page.Total != 1 || page.Summary.Accounts != 2 || page.Summary.Events != 23 || page.Items[0].Associated != 23 ||
		f.page(t, "?attribution=anonymous").Summary.Events != 0 || page.Summary.Devices != 1 {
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
		if a.UserID == "user-b" && a.Events != 1 || a.UserID == "user-a" && a.Events != 22 || f.page(t, "?accountRef="+a.Ref).Summary.Events != a.Events {
			t.Fatal(a)
		}
	}
	detail := f.detail(t, id)
	if len(detail.Events) != 20 || detail.Events[0].Account == nil || detail.Events[0].Account.UserID != "user-a" {
		t.Fatal("missing associated detail")
	}
	if _, err := f.hub.db.Exec("INSERT INTO accounts VALUES(?,?,?)", "reader", []byte("unused"), f.project); err != nil {
		t.Fatal(err)
	}
	if _, err := f.hub.db.Exec("INSERT INTO sessions VALUES(?,?,?)", hash("reader"), "reader", time.Now().Unix()+3600); err != nil {
		t.Fatal(err)
	}
	raw := checkDesktopResponse(t, f.request("GET", path, "", "reader"), 200)
	if strings.Contains(raw, "user-a") || strings.Contains(raw, "示例姓名") || strings.Contains(raw, `"account":`) || !strings.Contains(raw, `"attribution":"associated"`) {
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

func TestNameSnapshots(t *testing.T) {
	f := newErrorFixture(t)
	post := func(id, age int, fields string, status int) {
		t.Helper()
		body := strings.Replace(sampleReport, f.sample.EventID, fmt.Sprintf("%032x", id), 1)
		body = strings.Replace(body, "1797060720000", fmt.Sprint(f.now.UnixMilli()-int64(age)), 1)
		body = strings.Replace(body, "{", "{"+fields, 1)
		checkDesktopResponse(t, f.request("POST", collectPath, body, ""), status)
	}
	for _, fields := range []string{`"username":"only",`, `"userId":"a","username":"mail@example.test",`, `"userId":"a","username":null,`, `"userId":"a","username":"bad\nname",`, `"userId":"a","username":"foo","username":"bar",`} {
		post(1, 0, fields, 400)
	}
	post(1, 20, `"userId":"staff-1","username":"旧姓名",`, 204)
	post(2, 5, `"userId":"staff-1","username":"测试新名",`, 204)
	post(3, 10, `"userId":"staff-1","username":"延迟",`, 204)
	post(2, 0, `"userId":"staff-1","username":"重复",`, 204)
	post(4, 1, `"userId":"staff-1",`, 204)
	post(5, 0, "", 204)
	page := f.page(t, "")
	if page.Summary.Devices != 1 || page.Summary.Accounts != 1 || page.Summary.Associated != 4 || page.Summary.Events != 5 {
		t.Fatal(page)
	}
	path := issuesPath + "/" + page.Items[0].ID
	detail := f.detail(t, page.Items[0].ID)
	if detail.Events[0].Account != nil || detail.Events[1].Account.Username != "" || detail.Events[2].Account.Username != "测试新名" || detail.Events[3].Account.Username != "延迟" || detail.Events[4].Account.Username != "旧姓名" {
		t.Fatal(detail.Events)
	}
	for _, term := range []string{"试新", "staff-1"} {
		raw := checkDesktopResponse(t, f.request("POST", "/admin/report-accounts/search", fmt.Sprintf(`{"search":%q}`, term), "admin"), 200)
		if !strings.Contains(raw, "测试新名") || !strings.Contains(raw, "staff-1") {
			t.Fatal(raw)
		}
	}
	var impact desktoperrors.AccountPage
	raw := checkDesktopResponse(t, f.request("GET", path+"/accounts", "", "admin"), 200)
	if json.Unmarshal([]byte(raw), &impact) != nil || impact.Total != 1 || impact.Items[0].Username != "测试新名" || impact.Items[0].Events != 4 || impact.Items[0].LastSeen != f.now.UnixMilli()-1 {
		t.Fatal(raw)
	}
}
