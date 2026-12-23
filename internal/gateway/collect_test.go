package gateway

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/linlay/error-hub-server/internal/modules/errors/desktoperrors"
)

func TestIdentityIsolation(t *testing.T) {
	f := newErrorFixture(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f.hub.cfg.SSOPublicKey = &key.PublicKey
	f.hub.cfg.SSOIssuer = "https://issuer.invalid"
	f.hub.cfg.SSOAudience = "errors"
	token := func(subject string, edits ...func(jwt.MapClaims)) string {
		claims := jwt.MapClaims{"iat": f.now.Unix(), "exp": f.now.Unix() + 300, "iss": f.hub.cfg.SSOIssuer, "aud": "errors", "scope": "errors:write", "project_id": f.project, "sub": subject, "name": "Sample user"}
		for _, edit := range edits {
			edit(claims)
		}
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		tok.Header["typ"] = "at+jwt"
		s, err := tok.SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + s
	}
	post := func(code int, id int, values ...string) {
		body := strings.Replace(sampleReport, f.sample.EventID, fmt.Sprintf("%032x", id), 1)
		body = strings.Replace(body, "{", `{"requireAuth":true,`, 1)
		checkDesktopResponse(t, f.request("POST", collectPath, body, "", func(r *http.Request) {
			for _, v := range values {
				r.Header.Add("Authorization", v)
			}
		}), code)
	}
	good := token("user-a")
	feedbackReport := strings.Replace(contract(t, "feedback"), "{", `{"requireAuth":true,`, 1)
	for _, tc := range []struct {
		credential string
		code       int
	}{
		{good, 403},
		{token("user-a", func(c jwt.MapClaims) { c["scope"] = "feedback:write" }), 201},
	} {
		checkDesktopResponse(t, f.request("POST", "/api/v1/feedback", feedbackReport, "", func(r *http.Request) { r.Header.Set("Authorization", tc.credential) }), tc.code)
	}
	if count(t, f.hub.db, "SELECT count(*) FROM feedback WHERE account_subject='user-a'") != 1 {
		t.Fatal("feedback authorization")
	}

	post(401, 1)
	post(401, 1, "")
	post(401, 1, "Basic test")
	post(401, 1, good, good)
	post(401, 1, good+"bad")
	for field, value := range map[string]any{"iss": "wrong", "aud": "another", "iat": f.now.Unix() + 600, "exp": f.now.Unix() - 1, "sub": ""} {
		post(401, 1, token("user-a", func(c jwt.MapClaims) { c[field] = value }))
	}
	post(403, 1, token("user-a", func(c jwt.MapClaims) { c["project_id"] = "wrong" }))
	post(401, 1, token("user-a", func(c jwt.MapClaims) { c["aud"] = []string{"errors", "other"} }))
	post(401, 1, token("user-a", func(c jwt.MapClaims) { c["exp"] = f.now.Unix() + 901 }))
	post(403, 1, token("user-a", func(c jwt.MapClaims) { c["scope"] = "other" }))
	post(403, 1, token("user-a", func(c jwt.MapClaims) { c["scope"] = "other errors:write" }))
	for _, modify := range []func(*http.Request){
		func(r *http.Request) { r.Header.Del("X-Device-ID") },
		func(r *http.Request) { r.Header.Add("X-Device-ID", f.sample.DeviceID) },
		func(r *http.Request) { r.Header.Set("X-User-Id", "spoofed") },
	} {
		checkDesktopResponse(t, f.request("POST", collectPath, sampleReport, "", modify), 400)
	}
	checkDesktopResponse(t, f.request("POST", collectPath, sampleReport, "", func(r *http.Request) { r.Header.Set("Authorization", "Bearer invalid") }), 401)
	if f.page(t, "").Total != 0 {
		t.Fatal("invalid event stored")
	}
	f.send(t, f.sample)
	post(204, 1, good)
	post(204, 2, token("user-b"))
	for i := 3; i <= 24; i++ {
		post(204, i, good)
	}
	post(204, 2, good)
	page := f.page(t, "?host=desktop&authMode=authenticated")
	if page.Total != 1 || page.Summary.Accounts != 2 || page.Summary.Events != 23 || page.Items[0].Authenticated != 23 ||
		f.page(t, "?authMode=anonymous").Summary.Events != 1 {
		t.Fatal(page)
	}
	id := page.Items[0].ID
	path := issuesPath + "/" + id
	var impact desktoperrors.AccountPage
	for i := 1; i <= 2; i++ {
		raw := checkDesktopResponse(t, f.request("GET", fmt.Sprintf("%s/accounts?pageSize=1&page=%d&authMode=authenticated", path, i), "", "admin"), 200)
		if json.Unmarshal([]byte(raw), &impact) != nil || impact.Total != 2 || len(impact.Items) != 1 {
			t.Fatal(raw)
		}
		a := impact.Items[0]
		if a.Subject == "user-b" && a.Events != 1 || a.Subject == "user-a" && a.Events != 22 || f.page(t, "?accountRef="+a.Ref).Summary.Events != a.Events {
			t.Fatal(a)
		}
	}
	detail := f.detail(t, id)
	if len(detail.Events) != 20 || detail.Events[0].Account.Subject != "user-a" {
		t.Fatal("missing authenticated detail")
	}
	if _, err := f.hub.db.Exec("INSERT INTO accounts VALUES(?,?,?)", "reader", []byte("unused"), f.project); err != nil {
		t.Fatal(err)
	}
	if _, err := f.hub.db.Exec("INSERT INTO sessions VALUES(?,?,?)", hash("reader"), "reader", time.Now().Unix()+3600); err != nil {
		t.Fatal(err)
	}
	raw := checkDesktopResponse(t, f.request("GET", path, "", "reader"), 200)
	if strings.Contains(raw, "user-a") || strings.Contains(raw, `"account":`) || !strings.Contains(raw, `"authMode":"authenticated"`) {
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
	if !strings.Contains(raw, `"authenticated":23`) || strings.Contains(raw, "user-") {
		t.Fatal(raw)
	}
}

func TestTelemetryCollectorHostPolicy(t *testing.T) {
	f := newErrorFixture(t)
	check := func(host string, code int) {
		t.Helper()
		for _, path := range []string{"events", "profile", "feedback", "usage", "rollout"} {
			checkDesktopResponse(t, f.request("POST", "/api/v1/"+path, "{}", "", func(r *http.Request) {
				r.Host = host
				r.Header.Set("X-Forwarded-Host", "localhost")
				r.Header.Set("X-Project-ID", "not-a-project")
			}), code)
		}
	}
	check("localhost:8188", 404)
	check("127.0.0.1", 404)
	check("[::1]:8188", 404)
	check("localhost.invalid", 403)
	f.hub.cfg.AllowedHosts = []string{"telemetry.example:8443"}
	check("localhost", 403)
	check("telemetry.example", 403)
	check("TELEMETRY.example:8443", 404)
}
