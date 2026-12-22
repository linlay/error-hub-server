CREATE TABLE IF NOT EXISTS projects(
 id TEXT PRIMARY KEY CHECK(id IN ('desktop','webclient','platform','mobile')),
 enabled INTEGER NOT NULL DEFAULT 1
);
INSERT OR IGNORE INTO projects(id) VALUES ('desktop'),('webclient'),('platform'),('mobile');
