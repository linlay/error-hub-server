CREATE TABLE IF NOT EXISTS projects(id TEXT PRIMARY KEY, name TEXT NOT NULL, environment TEXT NOT NULL, kind TEXT NOT NULL,
 enabled INTEGER NOT NULL, token_hash BLOB, brand TEXT NOT NULL, UNIQUE(brand,environment,name));
