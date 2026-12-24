package desktoperrors

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/linlay/error-hub-server/internal/store/schema"
	_ "modernc.org/sqlite"
)

const (
	maxEvents     = 50_000
	deleteExpired = "DELETE FROM desktop_error_event WHERE occurred_at <= ?"
)

var ErrNotFound = errors.New("desktop error not found")

type Store struct {
	db      *sql.DB
	service bool
}

func Open(ctx context.Context, path string) (*Store, error) { return OpenProject(ctx, path, false) }
func OpenProject(ctx context.Context, path string, service bool) (*Store, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("desktop error database path required")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, service: service}
	if err := s.init(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) init(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, schema.DesktopErrors)
	if err != nil {
		return err
	}
	// CREATE TABLE IF NOT EXISTS cannot upgrade a different account layout.
	// Check before expiry or intake can touch an incompatible event store.
	if _, err = s.db.ExecContext(ctx, `SELECT a.issuer,a.subject,a.name,e.account_ref,d.authenticated,d.authenticated_fatal
 FROM report_account a,desktop_error_event e,daily d LIMIT 0`); err != nil {
		return fmt.Errorf("incompatible event schema: %w", err)
	}
	return s.expire(ctx, time.Now())
}

// Expire on startup and access, including during periods without new reports.
func (s *Store) expire(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, deleteExpired, now.Add(-retention).UnixMilli())
	return err
}

func (s *Store) RecordClient(ctx context.Context, data []byte, project, device string, account *Account, now time.Time) error {
	if s.service {
		return ErrInvalid
	}
	r, err := decodeClient(data, project, device, account, now)
	if err != nil {
		return err
	}
	return s.save(ctx, r, now, true)
}

func (s *Store) Record(ctx context.Context, data []byte, instance string, account *Account, now time.Time) error {
	r, err := decodeReport(data, instance, s.service, account, now)
	if err != nil {
		return err
	}
	return s.save(ctx, r, now, false)
}
func (s *Store) save(ctx context.Context, r Report, now time.Time, fixed bool) error {
	// Re-encode the validated public projection only. Never persist the request
	// bytes, headers, IP address or the random device identifier.
	account := r.Account
	if account != nil {
		r.Account = &Account{Name: account.Name}
	}
	detail, err := json.Marshal(r.Event)
	if err != nil {
		return err
	}

	id := r.issueID()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, deleteExpired, now.Add(-retention).UnixMilli()); err != nil {
		return err
	}
	created, err := tx.ExecContext(ctx, `
		INSERT INTO desktop_error_issue(id, module, action, code, error_type)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`,
		id, r.Module, r.Action, r.Code, r.ErrorType)
	if err != nil {
		return err
	}
	if n, _ := created.RowsAffected(); n == 1 {
		if _, err = tx.ExecContext(ctx, `UPDATE desktop_error_issue SET (status,resolved_at)=(SELECT status,resolved_at FROM issue_history WHERE issue_id=? ORDER BY seq DESC LIMIT 1) WHERE id=? AND EXISTS(SELECT 1 FROM issue_history WHERE issue_id=?)`, id, id, id); err != nil {
			return err
		}
	}
	var ref *string
	if account != nil {
		var key string
		err = tx.QueryRowContext(ctx, `INSERT INTO report_account(ref,issuer,subject,name) VALUES(lower(hex(randomblob(16))),?,?,?)
 ON CONFLICT(issuer,subject) DO UPDATE SET name=excluded.name RETURNING ref`, account.Issuer, account.Subject, account.Name).Scan(&key)
		if err != nil {
			return err
		}
		ref = &key
		// Named clients share one installation ID across all three sources.
		if !fixed {
			r.DeviceID = key + ":" + r.DeviceID
		}
	}
	device := sha256.Sum256([]byte(r.DeviceID))
	result, err := tx.ExecContext(ctx, `
 INSERT INTO desktop_error_event(event_id, issue_id, device_hash, occurred_at, version, os, severity, detail, account_ref)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(event_id) DO NOTHING`,
		r.EventID, id, device[:], r.OccurredAt, r.Version, r.OS, r.Severity, string(detail), ref)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		// A duplicate may claim a different issue. Roll back even that new issue.
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO daily(day,total,fatal,authenticated,authenticated_fatal)
 VALUES(date(?/1000,'unixepoch'),1,?,?,?) ON CONFLICT(day) DO UPDATE SET
 total=total+1, fatal=fatal+excluded.fatal,
 authenticated=authenticated+excluded.authenticated,
 authenticated_fatal=authenticated_fatal+excluded.authenticated_fatal`,
		r.OccurredAt, r.Severity == "fatal", account != nil, account != nil && r.Severity == "fatal"); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM daily WHERE day < date(?/1000,'unixepoch','-179 days')`, now.UnixMilli()); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO issue_history(issue_id,changed_at,actor,previous,status)
 SELECT id,?,'system',status,'regressed' FROM desktop_error_issue WHERE id=? AND status='resolved' AND resolved_at<?`, now.UnixMilli(), id, r.OccurredAt); err != nil {
		return err
	}
	// An offline client may deliver a previously unseen event after resolution.
	if _, err := tx.ExecContext(ctx, `
		UPDATE desktop_error_issue SET status = 'regressed', resolved_at = NULL
		WHERE id = ? AND status = 'resolved' AND resolved_at < ?`, id, r.OccurredAt); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM desktop_error_event WHERE rowid IN (
			SELECT rowid FROM desktop_error_event ORDER BY rowid
			LIMIT MAX(0, (SELECT count(*) FROM desktop_error_event) - ?)
		)`, maxEvents); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetStatus(ctx context.Context, id string, data []byte, now time.Time) (string, error) {
	return s.ChangeStatus(ctx, id, data, now, "admin")
}
func (s *Store) ChangeStatus(ctx context.Context, id string, data []byte, now time.Time, actor string) (string, error) {
	if !idPattern.MatchString(id) {
		return "", ErrNotFound
	}
	status, err := DecodeStatus(data)
	if err != nil {
		return "", err
	}
	if err := s.expire(ctx, now); err != nil {
		return "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var prev string
	if err = tx.QueryRowContext(ctx, "SELECT status FROM desktop_error_issue WHERE id=?", id).Scan(&prev); errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	} else if err != nil {
		return "", err
	}
	// Repeating the same PUT must not move the resolution boundary.
	res, err := tx.ExecContext(ctx, `
		UPDATE desktop_error_issue SET status = ?,
			resolved_at = CASE WHEN ? = 'resolved' THEN coalesce(resolved_at, ?) END
		WHERE id = ?`, status, status, now.UnixMilli(), id)
	if err != nil {
		return "", err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", ErrNotFound
	}
	if prev != status {
		if _, err = tx.ExecContext(ctx, `INSERT INTO issue_history(issue_id,changed_at,actor,previous,status,resolved_at) SELECT id,?,?,?,status,resolved_at FROM desktop_error_issue WHERE id=?`, now.UnixMilli(), actor, prev, id); err != nil {
			return "", err
		}
	}
	return status, tx.Commit()
}

// VersionQuality uses the retained events without changing the project schema.
func (s *Store) VersionQuality(ctx context.Context, version string, since time.Time) (total, fatal int, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT count(*),count(*) FILTER (WHERE severity='fatal') FROM desktop_error_event WHERE version=? AND occurred_at>=?", version, since.UnixMilli()).Scan(&total, &fatal)
	return
}

type ErrorVersionStats struct {
	Version               string
	Events                int
	AffectedInstallations int
}

type ErrorVersionReport struct {
	Versions              []ErrorVersionStats
	TotalEvents           int
	AffectedInstallations int
	EarliestRetainedAt    *int64
	LatestRetainedAt      *int64
	RetainedEvents        int
	Truncated             bool
}

// VersionQualitySummary aggregates retained events per version and deduplicated
// installations over [fromMs, toMs), flagging whether retention or capacity pruning occurred.
func (s *Store) VersionQualitySummary(ctx context.Context, fromMs, toMs int64, now time.Time) (ErrorVersionReport, error) {
	if err := s.expire(ctx, now); err != nil {
		return ErrorVersionReport{}, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ErrorVersionReport{}, err
	}
	defer tx.Rollback()

	out := ErrorVersionReport{Versions: []ErrorVersionStats{}}
	var minTs, maxTs sql.NullInt64
	if err = tx.QueryRowContext(ctx, "SELECT count(*), min(occurred_at), max(occurred_at) FROM desktop_error_event").Scan(&out.RetainedEvents, &minTs, &maxTs); err != nil {
		return ErrorVersionReport{}, err
	}
	if minTs.Valid {
		v := minTs.Int64
		out.EarliestRetainedAt = &v
	}
	if maxTs.Valid {
		v := maxTs.Int64
		out.LatestRetainedAt = &v
	}
	if err = tx.QueryRowContext(ctx, "SELECT count(*), count(DISTINCT device_hash) FROM desktop_error_event WHERE occurred_at >= ? AND occurred_at < ?", fromMs, toMs).Scan(&out.TotalEvents, &out.AffectedInstallations); err != nil {
		return ErrorVersionReport{}, err
	}

	rows, err := tx.QueryContext(ctx, "SELECT version, count(*), count(DISTINCT device_hash) FROM desktop_error_event WHERE occurred_at >= ? AND occurred_at < ? GROUP BY version", fromMs, toMs)
	if err != nil {
		return ErrorVersionReport{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var row ErrorVersionStats
		if err = rows.Scan(&row.Version, &row.Events, &row.AffectedInstallations); err != nil {
			return ErrorVersionReport{}, err
		}
		out.Versions = append(out.Versions, row)
	}
	if err = rows.Err(); err != nil {
		return ErrorVersionReport{}, err
	}

	fromDay := time.UnixMilli(fromMs).UTC().Format(time.DateOnly)
	toDay := time.UnixMilli(toMs - 1).UTC().Format(time.DateOnly)
	var dailySum int
	if err = tx.QueryRowContext(ctx, "SELECT coalesce(sum(total),0) FROM daily WHERE day BETWEEN ? AND ?", fromDay, toDay).Scan(&dailySum); err != nil {
		return ErrorVersionReport{}, err
	}
	if dailySum > out.TotalEvents || out.RetainedEvents >= maxEvents || fromMs < now.UTC().Add(-retention).UnixMilli() {
		out.Truncated = true
	}
	return out, nil
}

func (s *Store) OpenFatal(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT count(DISTINCT e.issue_id) FROM desktop_error_event e JOIN desktop_error_issue i ON e.issue_id=i.id WHERE e.severity='fatal' AND i.status!='resolved'").Scan(&n)
	return n, err
}
