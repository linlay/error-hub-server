-- Existing Error Hub tables keep their original layout.
CREATE TABLE IF NOT EXISTS accounts(username TEXT PRIMARY KEY, password BLOB NOT NULL, project TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS sessions(digest BLOB PRIMARY KEY, username TEXT NOT NULL, expires INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS sessions_expiry ON sessions(expires);
CREATE TABLE IF NOT EXISTS projects(
 id TEXT PRIMARY KEY, name TEXT NOT NULL, environment TEXT NOT NULL, kind TEXT NOT NULL,
 enabled INTEGER NOT NULL, token_hash BLOB, UNIQUE(name,environment)
);

CREATE TABLE IF NOT EXISTS audit_log(
 seq INTEGER PRIMARY KEY, at INTEGER NOT NULL, actor TEXT NOT NULL,
 action TEXT NOT NULL, target_type TEXT NOT NULL, target_id TEXT NOT NULL, detail TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS audit_log_by_time ON audit_log(at);

-- Only a device's latest validated profile is retained. The digest is project scoped.
CREATE TABLE IF NOT EXISTS client_profile(
 project_id TEXT NOT NULL REFERENCES projects(id), device_hash BLOB NOT NULL,
 deployment_mode TEXT NOT NULL, channel TEXT NOT NULL, version TEXT NOT NULL,
 os TEXT NOT NULL, os_version TEXT NOT NULL, arch TEXT NOT NULL,
 component_versions TEXT NOT NULL, toolchains TEXT NOT NULL, hardware TEXT NOT NULL DEFAULT '{}',
 first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL, window_start INTEGER NOT NULL,
 refreshed INTEGER NOT NULL, PRIMARY KEY(project_id,device_hash)
);
CREATE INDEX IF NOT EXISTS client_profile_by_seen ON client_profile(project_id,last_seen);
CREATE INDEX IF NOT EXISTS client_profile_expiry ON client_profile(last_seen);
CREATE TABLE IF NOT EXISTS client_profile_daily(
 project_id TEXT NOT NULL REFERENCES projects(id), day TEXT NOT NULL,
 deployment_mode TEXT NOT NULL, version TEXT NOT NULL, os TEXT NOT NULL, devices INTEGER NOT NULL,
 PRIMARY KEY(project_id,day,deployment_mode,version,os)
);
CREATE INDEX IF NOT EXISTS client_profile_daily_expiry ON client_profile_daily(day);

-- Free text and opt-in context stay out of audit records and aggregates.
CREATE TABLE IF NOT EXISTS feedback(
 project_id TEXT NOT NULL REFERENCES projects(id), id TEXT NOT NULL,
 created_at INTEGER NOT NULL, status TEXT NOT NULL DEFAULT 'open'
 CHECK(status IN ('open','triaged','planned','resolved','closed')),
 category TEXT NOT NULL CHECK(category IN ('bug','feature','experience','performance','other')),
 content TEXT NOT NULL, contact TEXT NOT NULL, context TEXT,
 account_issuer TEXT NOT NULL, account_subject TEXT NOT NULL, account_name TEXT NOT NULL,
 PRIMARY KEY(project_id,id)
);
CREATE INDEX IF NOT EXISTS feedback_by_time ON feedback(project_id,created_at DESC,id);
CREATE INDEX IF NOT EXISTS feedback_by_status ON feedback(project_id,status,created_at DESC);
CREATE INDEX IF NOT EXISTS feedback_expiry ON feedback(created_at);
CREATE TABLE IF NOT EXISTS feedback_history(
 seq INTEGER PRIMARY KEY, project_id TEXT NOT NULL, feedback_id TEXT NOT NULL,
 changed_at INTEGER NOT NULL, actor TEXT NOT NULL, previous TEXT NOT NULL, status TEXT NOT NULL,
 FOREIGN KEY(project_id,feedback_id) REFERENCES feedback(project_id,id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS feedback_history_by_id ON feedback_history(project_id,feedback_id,seq);

-- The only per-installation field is a short-lived, day-scoped digest.
CREATE TABLE IF NOT EXISTS usage_device_dedup(
 project_id TEXT NOT NULL REFERENCES projects(id), day TEXT NOT NULL, device_hash BLOB NOT NULL,
 PRIMARY KEY(project_id,day,device_hash)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS usage_dedup_expiry ON usage_device_dedup(day);
CREATE TABLE IF NOT EXISTS usage_daily(
 project_id TEXT NOT NULL REFERENCES projects(id), day TEXT NOT NULL,
 deployment_mode TEXT NOT NULL, version TEXT NOT NULL, os TEXT NOT NULL,
 metric_type TEXT NOT NULL, metric_key TEXT NOT NULL, events INTEGER NOT NULL, devices INTEGER NOT NULL,
 PRIMARY KEY(project_id,day,metric_type,metric_key,deployment_mode,version,os)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS usage_daily_expiry ON usage_daily(day);

-- Editable drafts and a bounded, append-only publication history.
CREATE TABLE IF NOT EXISTS rollout_flag(
 project_id TEXT NOT NULL REFERENCES projects(id), key TEXT NOT NULL, body TEXT NOT NULL,
 PRIMARY KEY(project_id,key)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS rollout_channel(
 project_id TEXT NOT NULL REFERENCES projects(id), key TEXT NOT NULL, body TEXT NOT NULL,
 PRIMARY KEY(project_id,key)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS rollout_snapshot(
 project_id TEXT NOT NULL REFERENCES projects(id), version INTEGER NOT NULL,
 created_at INTEGER NOT NULL, actor TEXT NOT NULL, restored_from INTEGER NOT NULL,
 payload BLOB NOT NULL, signature BLOB NOT NULL,
 PRIMARY KEY(project_id,version)
) WITHOUT ROWID;
