package desktoperrors

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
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
	db     *sql.DB
	source Source
}

func Open(ctx context.Context, path string) (*Store, error) { return OpenProject(ctx, path, Desktop) }
func OpenProject(ctx context.Context, path string, source Source) (*Store, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("desktop error database path required")
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, source: source}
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
	return s.expire(ctx, time.Now())
}

// Expire on startup and access, including during periods without new reports.
func (s *Store) expire(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, deleteExpired, now.Add(-retention).UnixMilli())
	return err
}

func (s *Store) Record(ctx context.Context, data *Envelope, instance string, now time.Time) error {
	r, err := decodeReport(data, instance, s.source, now)
	if err != nil {
		return err
	}
	return s.save(ctx, r, now)
}
func (s *Store) save(ctx context.Context, r Report, now time.Time) error {
	// Re-encode the validated public projection only. Never persist the request
	// bytes, headers, IP address or the random device identifier.
	account := r.Account
	r.Account = nil
	detail, err := json.Marshal(r.Event)
	if err != nil {
		return err
	}

	id := r.issueID(s.source)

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
	var username string
	if account != nil {
		username = account.Username
		var key string
		var namedAt int64
		if username != "" {
			namedAt = r.OccurredAt
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO report_account(ref,user_id,username,named_at)
 VALUES(lower(hex(randomblob(16))),?,?,?)
 ON CONFLICT(user_id) DO UPDATE SET
 username=CASE WHEN excluded.named_at>=named_at THEN excluded.username ELSE username END,
 named_at=max(named_at,excluded.named_at) RETURNING ref`, account.UserID, username, namedAt).Scan(&key)
		if err != nil {
			return err
		}
		ref = &key
	}
	device := sha256.Sum256([]byte(r.DeviceID))
	result, err := tx.ExecContext(ctx, `
 INSERT INTO desktop_error_event(event_id, issue_id, device_hash, occurred_at, version, os, severity, detail, account_ref, username)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(event_id) DO NOTHING`,
		r.EventID, id, device[:], r.OccurredAt, r.Version, r.OS, r.Severity, string(detail), ref, username)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		// A duplicate may claim a different issue. Roll back even that new issue.
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO daily(day,total,fatal,associated,associated_fatal)
 VALUES(date(?/1000,'unixepoch'),1,?,?,?) ON CONFLICT(day) DO UPDATE SET
 total=total+1, fatal=fatal+excluded.fatal,
 associated=associated+excluded.associated,
 associated_fatal=associated_fatal+excluded.associated_fatal`,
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
