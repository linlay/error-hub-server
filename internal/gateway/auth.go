package gateway

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/linlay/error-hub-server/internal/platform"
	"golang.org/x/crypto/bcrypt"
)

const cookieName = "error_hub_session"

type account struct {
	Username string `json:"username"`
	Project  string `json:"project"` // The sole administrator has no project restriction.
}
type accountKey struct{}

func current(r *http.Request) account { return r.Context().Value(accountKey{}).(account) }

var usernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{2,39}$`)

const maxPasswordBytes = 72 // bcrypt input limit

func validPassword(p string) bool {
	return len(p) <= maxPasswordBytes && utf8.RuneCountInString(p) >= 8
}

// Earlier versions allowed passwords with fewer than eight multibyte characters.
func matchesPassword(encoded []byte, p string) bool {
	return len(p) <= maxPasswordBytes && bcrypt.CompareHashAndPassword(encoded, []byte(p)) == nil
}

func (h *Hub) bootstrap(password string) error {
	var n int
	if err := h.db.QueryRow("SELECT COUNT(*) FROM accounts").Scan(&n); err != nil || n > 0 {
		return err
	}
	if password == "" {
		password = random(16)
		path := filepath.Join(h.cfg.Dir, "initial-password.txt")
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = f.WriteString(password + "\n")
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if !validPassword(password) {
		return errors.New("initial password must be at least 8 characters and at most 72 bytes")
	}
	encoded, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = h.db.Exec("INSERT INTO accounts(username,password,project) VALUES ('admin',?,'')", encoded)
	return err
}

type loginLimiter struct {
	sync.Mutex
	start  time.Time
	counts map[netip.Addr]int
	total  int
}

func (l *loginLimiter) allow(remote string) bool {
	l.Lock()
	defer l.Unlock()
	if time.Since(l.start) >= time.Minute {
		l.counts = make(map[netip.Addr]int)
		l.total = 0
		l.start = time.Now()
	}
	ap, _ := netip.ParseAddrPort(remote)
	if l.total >= 120 || l.counts[ap.Addr()] >= 12 {
		return false
	}
	l.counts[ap.Addr()]++
	l.total++
	return true
}
func (h *Hub) setCookie(w http.ResponseWriter, token string, age int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/admin", MaxAge: age, HttpOnly: true, Secure: h.cfg.Secure, SameSite: http.SameSiteStrictMode})
}
func (h *Hub) login(w http.ResponseWriter, r *http.Request) {
	if !h.loginLimit.allow(r.RemoteAddr) {
		w.Header().Set("Retry-After", "60")
		writeError(w, 429, "Try again later")
		return
	}
	var in struct{ Username, Password string }
	if !readJSON(w, r, &in) {
		return
	}
	var u account
	var encoded []byte
	err := h.db.QueryRowContext(r.Context(), "SELECT username,project,password FROM accounts WHERE username=?", in.Username).Scan(&u.Username, &u.Project, &encoded)
	if err != nil || !matchesPassword(encoded, in.Password) {
		writeError(w, 401, "Invalid credentials")
		return
	}
	token := random(32)
	res, err := h.db.ExecContext(r.Context(), `INSERT INTO sessions SELECT ?,username,? FROM accounts WHERE username=? AND password=?`, hash(token), time.Now().Add(12*time.Hour).Unix(), in.Username, encoded)
	if err != nil {
		storageFailure(w)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		writeError(w, 401, "Retry login")
		return
	}
	h.setCookie(w, token, 43200)
	writeJSON(w, 200, u)
}
func (h *Hub) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var u account
		c, err := r.Cookie(cookieName)
		if err != nil || h.db.QueryRowContext(r.Context(), `SELECT a.username,a.project FROM sessions s JOIN accounts a ON s.username=a.username WHERE s.digest=? AND s.expires>?`, hash(c.Value), time.Now().Unix()).Scan(&u.Username, &u.Project) != nil {
			writeError(w, 401, "Login required")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), accountKey{}, u)))
	})
}
func (h *Hub) logout(w http.ResponseWriter, r *http.Request) {
	c, _ := r.Cookie(cookieName)
	if _, err := h.db.Exec("DELETE FROM sessions WHERE digest=?", hash(c.Value)); err != nil {
		storageFailure(w)
		return
	}
	h.setCookie(w, "", -1)
	w.WriteHeader(204)
}
func (h *Hub) password(w http.ResponseWriter, r *http.Request) {
	var in struct{ Old, New string }
	if !readJSON(w, r, &in) {
		return
	}
	user := current(r).Username
	var old []byte
	if !validPassword(in.New) || in.New == in.Old || h.db.QueryRow("SELECT password FROM accounts WHERE username=?", user).Scan(&old) != nil || !matchesPassword(old, in.Old) {
		writeError(w, 400, "Invalid password")
		return
	}
	pw, err := bcrypt.GenerateFromPassword([]byte(in.New), bcrypt.DefaultCost)
	if err != nil {
		storageFailure(w)
		return
	}
	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		storageFailure(w)
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec("UPDATE accounts SET password=? WHERE username=? AND password=?", pw, user, old)
	if err != nil {
		storageFailure(w)
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		writeError(w, 409, "Retry login")
		return
	}
	if _, err = tx.Exec("DELETE FROM sessions WHERE username=?", user); err != nil || platform.Audit(tx, user, "password.changed", "member", user, "") != nil || tx.Commit() != nil {
		storageFailure(w)
		return
	}
	h.setCookie(w, "", -1)
	w.WriteHeader(204)
}
func admin(w http.ResponseWriter, r *http.Request) bool {
	if current(r).Project != "" {
		writeError(w, 403, "Admin required")
		return false
	}
	return true
}
func storageFailure(w http.ResponseWriter) { writeError(w, 503, "Storage unavailable") }
func (h *Hub) accounts(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		rows, err := h.db.Query("SELECT username,project FROM accounts WHERE project<>'' ORDER BY username")
		if err != nil {
			storageFailure(w)
			return
		}
		defer rows.Close()
		users := []account{}
		for rows.Next() {
			var u account
			if err = rows.Scan(&u.Username, &u.Project); err != nil {
				storageFailure(w)
				return
			}
			users = append(users, u)
		}
		if rows.Err() != nil {
			storageFailure(w)
			return
		}
		writeJSON(w, 200, users)
	case http.MethodPost:
		var in struct{ Username, Project, Password string }
		if !readJSON(w, r, &in) {
			return
		}
		if _, ok := h.lookup(in.Project); !ok || !usernamePattern.MatchString(in.Username) || !validPassword(in.Password) || in.Username == "admin" {
			writeError(w, 400, "Invalid user")
			return
		}
		pw, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
		if err != nil {
			storageFailure(w)
			return
		}
		tx, err := h.db.BeginTx(r.Context(), nil)
		if err != nil {
			storageFailure(w)
			return
		}
		defer tx.Rollback()
		if _, err = tx.Exec("INSERT INTO accounts VALUES(?,?,?)", in.Username, pw, in.Project); err != nil {
			writeError(w, 409, "Name already in use")
			return
		}
		if platform.Audit(tx, current(r).Username, "member.created", "member", in.Username, in.Project) != nil || tx.Commit() != nil {
			storageFailure(w)
			return
		}
		w.WriteHeader(204)
	case http.MethodDelete:
		name := chi.URLParam(r, "username")
		if name == "admin" {
			writeError(w, 403, "Administrator cannot be removed")
			return
		}
		if err := h.revoke(r.Context(), current(r).Username, name); err != nil {
			storageFailure(w)
			return
		}
		w.WriteHeader(204)
	}
}
func (h *Hub) revoke(ctx context.Context, actor, name string) error {
	tx, err := h.db.BeginTx(ctx, &sql.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec("DELETE FROM accounts WHERE username=? AND project<>''", name)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if err = platform.Audit(tx, actor, "member.removed", "member", name, ""); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM sessions WHERE username=?", name); err != nil {
		return err
	}
	return tx.Commit()
}
