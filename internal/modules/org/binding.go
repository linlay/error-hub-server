package org

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"

	"github.com/linlay/error-hub-server/internal/platform"
)

type BindOutcome struct {
	Bound   bool   `json:"bound"`
	Matched bool   `json:"matched"`
	UserID  string `json:"userId,omitempty"`
}

func DeviceDigest(project, deviceID string) []byte {
	v := sha256.Sum256([]byte(project + "\x00" + deviceID))
	return v[:]
}

// Bind associates a project-scoped installation with a verified SSO identity.
// Switching accounts on a shared device closes the previous binding before creating the new one.
func Bind(ctx context.Context, db *sql.DB, project, deviceID, issuer, subject string, now time.Time) (BindOutcome, error) {
	if !validClaim(issuer) || !validClaim(subject) {
		return BindOutcome{}, platform.ErrInvalidJSON
	}
	digest := DeviceDigest(project, deviceID)
	stamp := now.UTC().UnixMilli()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return BindOutcome{}, err
	}
	defer tx.Rollback()

	var userID, status string
	err = tx.QueryRowContext(ctx, "SELECT id,status FROM org_user WHERE sso_issuer=? AND sso_subject=?", issuer, subject).Scan(&userID, &status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return BindOutcome{}, err
	}
	if err == nil && status == "inactive" {
		return BindOutcome{}, ErrUserInactive
	}
	matched := err == nil

	var activeSeq int64
	var curIssuer, curSubject string
	err = tx.QueryRowContext(ctx, `SELECT seq,sso_issuer,sso_subject FROM installation_binding
 WHERE project_id=? AND device_hash=? AND unbound_at IS NULL`, project, digest).Scan(&activeSeq, &curIssuer, &curSubject)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return BindOutcome{}, err
	}
	if err == nil {
		if curIssuer == issuer && curSubject == subject {
			return BindOutcome{Bound: true, Matched: matched, UserID: userID}, tx.Commit()
		}
		if _, err = tx.ExecContext(ctx, "UPDATE installation_binding SET unbound_at=? WHERE seq=?", stamp, activeSeq); err != nil {
			return BindOutcome{}, err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO installation_binding(project_id,device_hash,sso_issuer,sso_subject,source,bound_at,unbound_at)
 VALUES(?,?,?,?,'sso',?,NULL)`, project, digest, issuer, subject, stamp); err != nil {
		return BindOutcome{}, err
	}
	if err = tx.Commit(); err != nil {
		return BindOutcome{}, err
	}
	return BindOutcome{Bound: true, Matched: matched, UserID: userID}, nil
}

// Unbind ends the active binding for a verified SSO identity on an installation.
func Unbind(ctx context.Context, db *sql.DB, project, deviceID, issuer, subject string, now time.Time) error {
	digest := DeviceDigest(project, deviceID)
	stamp := now.UTC().UnixMilli()
	_, err := db.ExecContext(ctx, `UPDATE installation_binding SET unbound_at=?
 WHERE project_id=? AND device_hash=? AND sso_issuer=? AND sso_subject=? AND unbound_at IS NULL`,
		stamp, project, digest, issuer, subject)
	return err
}

// AdminUnbind lets an administrator revoke an active installation binding by short device prefix.
func AdminUnbind(ctx context.Context, db *sql.DB, actor, project, shortDeviceID string, now time.Time) error {
	stamp := now.UTC().UnixMilli()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `UPDATE installation_binding SET unbound_at=?
 WHERE project_id=? AND substr(lower(hex(device_hash)),1,12)=? AND unbound_at IS NULL`,
		stamp, project, shortDeviceID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	if err = platform.Audit(tx, actor, "org.binding.revoked", "installation", project+":"+shortDeviceID, ""); err != nil {
		return err
	}
	return tx.Commit()
}
