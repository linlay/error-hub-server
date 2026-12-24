package desktoperrors

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"github.com/linlay/error-hub-server/internal/modules/profile"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Issue struct {
	ID            string `json:"id"`
	Module        string `json:"module"`
	Action        string `json:"action"`
	Code          string `json:"code"`
	ErrorType     string `json:"errorType"`
	Severity      string `json:"severity"`
	Status        string `json:"status"`
	Version       string `json:"version"`
	OS            string `json:"os"`
	Host          string `json:"host,omitempty"`
	FirstSeen     int64  `json:"firstSeen"`
	LastSeen      int64  `json:"lastSeen"`
	Events        int    `json:"events"`
	Devices       int    `json:"devices"`
	Authenticated int    `json:"authenticated"`
	Accounts      int    `json:"accounts"`
}

type Summary struct {
	Events        int `json:"events"`
	Devices       int `json:"devices"`
	Authenticated int `json:"authenticated"`
	Accounts      int `json:"accounts"`
	Issues        int `json:"issues"`
	Fatal         int `json:"fatal"`
}

type Day struct {
	Day    string `json:"day"`
	Events int    `json:"events"`
}

type Page struct {
	Items    []Issue `json:"items"`
	Total    int     `json:"total"`
	Page     int     `json:"page"`
	PageSize int     `json:"pageSize"`
	Summary  Summary `json:"summary"`
	Trend    []Day   `json:"trend"`
}

type Detail struct {
	Issue  Issue   `json:"issue"`
	Events []Event `json:"events"`
}

const joinEvents = " FROM desktop_error_event e JOIN desktop_error_issue i ON i.id = e.issue_id WHERE 1=1"

func (s *Store) filters(q url.Values, page *Page, now time.Time) (string, []any, error) {
	from := joinEvents
	var args []any
	var days int
	var fromMs, toMs *int64
	for key, values := range q {
		if len(values) != 1 || values[0] == "" {
			return "", nil, ErrInvalid
		}
		value := values[0]
		switch key {
		case "page", "pageSize":
			if page == nil {
				return "", nil, ErrInvalid
			}
			n, err := strconv.ParseUint(value, 10, 31)
			if err != nil || n == 0 {
				return "", nil, ErrInvalid
			}
			if key == "page" {
				page.Page = int(n)
			} else {
				page.PageSize = min(100, int(n))
			}
			continue
		case "days":
			n, err := strconv.Atoi(value)
			if err != nil || (n != 1 && n != 7 && n != 30) {
				return "", nil, ErrInvalid
			}
			days = n
			continue
		case "from", "to":
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 0 {
				return "", nil, ErrInvalid
			}
			if key == "from" {
				fromMs = &n
			} else {
				toMs = &n
			}
			continue
		case "module", "status", "os", "severity":
			allowed := map[string][]string{
				"module": modules, "status": statuses, "os": systems, "severity": severities,
			}
			if !slices.Contains(allowed[key], value) && !(s.service && (key == "module" || key == "os") && identifier.MatchString(value)) {
				return "", nil, ErrInvalid
			}
			from += " AND " + key + " = ?"
		case "authMode":
			if s.service || (value != "anonymous" && value != "authenticated") {
				return "", nil, ErrInvalid
			}
			if value == "anonymous" {
				from += " AND e.account_ref IS NULL"
			} else {
				from += " AND e.account_ref IS NOT NULL"
			}
			continue
		case "accountRef":
			if s.service || !idPattern.MatchString(value) {
				return "", nil, ErrInvalid
			}
			from += " AND e.account_ref=?"
		case "deploymentMode":
			if !profile.ValidMode(value) {
				return "", nil, ErrInvalid
			}
			from += " AND json_extract(e.detail,'$.deploymentMode')=?"
		case "host":
			if !slices.Contains(hosts, value) {
				return "", nil, ErrInvalid
			}
			from += " AND json_extract(e.detail,'$.host')=?"
		case "version":
			if (!s.service && !profile.ValidVersion(value)) || !identifier.MatchString(value) {
				return "", nil, ErrInvalid
			}
			from += " AND e.version = ?"
		case "eventId":
			if !idPattern.MatchString(value) {
				return "", nil, ErrInvalid
			}
			from += " AND e.event_id = ?"
		case "deviceRef":
			digest, err := hex.DecodeString(value)
			if len(value) != 64 || strings.ToLower(value) != value || err != nil {
				return "", nil, ErrInvalid
			}
			from += " AND e.device_hash = ?"
			args = append(args, digest)
			continue
		default:
			return "", nil, ErrInvalid
		}
		args = append(args, value)
	}
	if days != 0 && (fromMs != nil || toMs != nil) {
		return "", nil, ErrInvalid
	}
	if fromMs != nil && toMs != nil && *fromMs >= *toMs {
		return "", nil, ErrInvalid
	}
	if days != 0 {
		from += " AND e.occurred_at >= ?"
		args = append(args, now.UTC().AddDate(0, 0, -days).UnixMilli())
	}
	if fromMs != nil {
		from += " AND e.occurred_at >= ?"
		args = append(args, *fromMs)
	}
	if toMs != nil {
		from += " AND e.occurred_at < ?"
		args = append(args, *toMs)
	}
	return from, args, nil
}

// Rank only matching events. The latest type, severity, os and version must
// come from the same row, with receipt order breaking ties within a millisecond.
func issues(ctx context.Context, tx *sql.Tx, from string, args []any, limit int, offset int64) ([]Issue, error) {
	rows, err := tx.QueryContext(ctx, `
		WITH ranked AS (
			SELECT i.id, e.rowid AS event_row, e.device_hash, e.account_ref, e.occurred_at,
				row_number() OVER (PARTITION BY i.id ORDER BY e.occurred_at DESC, e.rowid DESC) AS rank
			`+from+`
		), page AS (
			SELECT id, max(event_row) FILTER (WHERE rank=1) AS latest,
				min(occurred_at) AS first_seen, max(occurred_at) AS last_seen,
				count(*) AS events, count(DISTINCT device_hash) AS devices,count(account_ref) AS authenticated,count(DISTINCT account_ref) AS accounts
			FROM ranked GROUP BY id ORDER BY last_seen DESC, id LIMIT ? OFFSET ?
		)
		SELECT i.id, i.module, i.action, i.code, json_extract(e.detail, '$.errorType'), i.status,
			e.severity, e.version, e.os, p.first_seen, p.last_seen, p.events, p.devices,p.authenticated,p.accounts,coalesce(json_extract(e.detail,'$.host'),'')
		FROM page p JOIN desktop_error_issue i ON i.id = p.id
		JOIN desktop_error_event e ON e.rowid = p.latest
		ORDER BY p.last_seen DESC, p.id`, append(args, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Issue{}
	for rows.Next() {
		var i Issue
		if err := rows.Scan(&i.ID, &i.Module, &i.Action, &i.Code, &i.ErrorType, &i.Status,
			&i.Severity, &i.Version, &i.OS, &i.FirstSeen, &i.LastSeen, &i.Events, &i.Devices, &i.Authenticated, &i.Accounts, &i.Host); err != nil {
			return nil, err
		}
		result = append(result, i)
	}
	return result, rows.Err()
}

func (s *Store) List(ctx context.Context, q url.Values, now time.Time) (*Page, error) {
	result := &Page{Page: 1, PageSize: 20, Trend: []Day{}}
	from, args, err := s.filters(q, result, now)
	if err != nil {
		return nil, err
	}
	if err := s.expire(ctx, now); err != nil {
		return nil, err
	}
	// A single snapshot keeps summary, trend and paged results consistent.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	summary := &result.Summary
	err = tx.QueryRowContext(ctx, `
		SELECT count(*), count(DISTINCT e.device_hash), count(DISTINCT i.id),
			count(*) FILTER (WHERE e.severity='fatal'),count(e.account_ref),count(DISTINCT e.account_ref)`+from, args...).
		Scan(&summary.Events, &summary.Devices, &summary.Issues, &summary.Fatal, &summary.Authenticated, &summary.Accounts)
	if err != nil {
		return nil, err
	}
	result.Total = summary.Issues
	offset := int64(result.Page-1) * int64(result.PageSize)
	result.Items, err = issues(ctx, tx, from, args, result.PageSize, offset)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT date(e.occurred_at/1000, 'unixepoch') AS day, count(*)`+from+" GROUP BY day ORDER BY day", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var day Day
		if err := rows.Scan(&day.Day, &day.Events); err != nil {
			return nil, err
		}
		if len(result.Trend) > 0 {
			last, _ := time.Parse(time.DateOnly, result.Trend[len(result.Trend)-1].Day)
			for t := last.AddDate(0, 0, 1); t.Format(time.DateOnly) < day.Day; t = t.AddDate(0, 0, 1) {
				result.Trend = append(result.Trend, Day{Day: t.Format(time.DateOnly)})
			}
		}
		result.Trend = append(result.Trend, day)
	}
	return result, rows.Err()
}

func (s *Store) Detail(ctx context.Context, id string, q url.Values, now time.Time, viewAccounts bool) (*Detail, error) {
	if !idPattern.MatchString(id) {
		return nil, ErrNotFound
	}
	from, args, err := s.filters(q, nil, now)
	if err != nil {
		return nil, err
	}
	from += " AND i.id = ?"
	args = append(args, id)
	if err := s.expire(ctx, now); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	items, err := issues(ctx, tx, from, args, 1, 0)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, ErrNotFound
	}
	result := &Detail{Issue: items[0]}
	projection := "e.detail,lower(hex(e.device_hash))"
	if viewAccounts {
		projection += ",a.ref,a.subject,json_extract(e.detail,'$.account.name')"
		from = strings.Replace(from, " WHERE 1=1", " LEFT JOIN report_account a ON a.ref=e.account_ref WHERE 1=1", 1)
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+projection+from+" ORDER BY e.occurred_at DESC, e.rowid DESC LIMIT 20", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var detail []byte
		var event Event
		var deviceRef string
		var ref, subject, name sql.NullString
		fields := []any{&detail, &deviceRef}
		if viewAccounts {
			fields = append(fields, &ref, &subject, &name)
		}
		if err := rows.Scan(fields...); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(detail, &event); err != nil {
			return nil, err
		}
		event.DeviceRef = deviceRef
		event.Account = nil
		if ref.Valid {
			event.Account = &Account{Ref: ref.String, Subject: subject.String, Name: name.String}
		}
		result.Events = append(result.Events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(result.Events) == 0 {
		return nil, ErrNotFound
	}
	return result, nil
}

type Change struct {
	At       int64  `json:"at"`
	Actor    string `json:"actor"`
	Previous string `json:"previous"`
	Status   string `json:"status"`
}

func (s *Store) History(ctx context.Context, id string) ([]Change, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT changed_at,actor,previous,status FROM issue_history WHERE issue_id=? ORDER BY seq DESC LIMIT 50", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Change{}
	for rows.Next() {
		var c Change
		if err := rows.Scan(&c.At, &c.Actor, &c.Previous, &c.Status); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

type Daily struct {
	Day                string `json:"day"`
	Total              int    `json:"total"`
	Fatal              int    `json:"fatal"`
	Authenticated      int    `json:"authenticated"`
	AuthenticatedFatal int    `json:"authenticatedFatal"`
}

func (s *Store) DailyStats(ctx context.Context, now time.Time) ([]Daily, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT day,total,fatal,authenticated,authenticated_fatal FROM daily WHERE day>=date(?/1000,'unixepoch','-179 days') ORDER BY day", now.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Daily{}
	for rows.Next() {
		var c Daily
		if err := rows.Scan(&c.Day, &c.Total, &c.Fatal, &c.Authenticated, &c.AuthenticatedFatal); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
func (s *Store) Clean(ctx context.Context, now time.Time) error {
	if err := s.expire(ctx, now); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM daily WHERE day<date(?/1000,'unixepoch','-179 days')", now.UnixMilli())
	return err
}

type AccountImpact struct {
	Account
	Events   int   `json:"events"`
	LastSeen int64 `json:"lastSeen"`
}
type AccountPage struct {
	Items    []AccountImpact `json:"items"`
	Page     int             `json:"page"`
	PageSize int             `json:"pageSize"`
	Total    int             `json:"total"`
}

// Aggregate before pagination, independent of the 20 samples returned by Detail.
func (s *Store) Accounts(ctx context.Context, id string, q url.Values, now time.Time) (*AccountPage, error) {
	if !idPattern.MatchString(id) || s.service {
		return nil, ErrInvalid
	}
	page := Page{Page: 1, PageSize: 20}
	from, args, err := s.filters(q, &page, now)
	if err != nil {
		return nil, err
	}
	if err = s.expire(ctx, now); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	from += " AND i.id=? AND e.account_ref IS NOT NULL"
	args = append(args, id)
	out := &AccountPage{Items: []AccountImpact{}, Page: page.Page, PageSize: page.PageSize}
	if err = tx.QueryRowContext(ctx, "SELECT count(DISTINCT e.account_ref)"+from, args...).Scan(&out.Total); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `WITH hits AS (SELECT e.account_ref,count(*) AS n,max(e.occurred_at) AS last`+from+` GROUP BY e.account_ref)
 SELECT ref,subject,name,n,last FROM hits JOIN report_account ON ref=account_ref ORDER BY last DESC,ref LIMIT ? OFFSET ?`, append(args, page.PageSize, int64(page.Page-1)*int64(page.PageSize))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a AccountImpact
		if err = rows.Scan(&a.Ref, &a.Subject, &a.Name, &a.Events, &a.LastSeen); err != nil {
			return nil, err
		}
		out.Items = append(out.Items, a)
	}
	return out, rows.Err()
}

// Search text arrives in a POST body so it stays out of URLs and access logs.
func (s *Store) SearchAccounts(ctx context.Context, text string, now time.Time) ([]Account, error) {
	if s.service || text == "" || len(text) > 256 || strings.ContainsRune(text, 0) {
		return nil, ErrInvalid
	}
	if err := s.expire(ctx, now); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT ref,subject,name FROM report_account WHERE
 instr(lower(subject),lower(?))>0 OR instr(lower(name),lower(?))>0
 ORDER BY subject=? DESC,name,subject,ref LIMIT 20`, text, text, text)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		var a Account
		if err = rows.Scan(&a.Ref, &a.Subject, &a.Name); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
