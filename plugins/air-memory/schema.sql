CREATE TABLE IF NOT EXISTS memories (
 id TEXT PRIMARY KEY, scope TEXT NOT NULL CHECK(scope IN ('global','project','agent')),
 owner TEXT NOT NULL, kind TEXT NOT NULL, text TEXT NOT NULL, fingerprint TEXT NOT NULL,
 archived TEXT NOT NULL, updated INTEGER NOT NULL, version INTEGER NOT NULL, payload TEXT NOT NULL,
 strength INTEGER GENERATED ALWAYS AS (json_extract(payload,'$.strength')) STORED,
 CHECK((scope='global')=(owner=''))
);
CREATE INDEX IF NOT EXISTS timeline ON memories(scope,owner,archived,updated DESC);
CREATE INDEX IF NOT EXISTS recent ON memories(archived,updated DESC);
CREATE INDEX IF NOT EXISTS forgotten ON memories(scope,owner,fingerprint) WHERE archived='forgotten';
CREATE UNIQUE INDEX IF NOT EXISTS active_fact ON memories(scope,owner,kind,fingerprint) WHERE archived='';
CREATE INDEX IF NOT EXISTS keyed_fact ON memories(scope,owner,kind,json_extract(payload,'$.key'))
 WHERE archived='' AND json_extract(payload,'$.key') IS NOT NULL;
CREATE VIRTUAL TABLE IF NOT EXISTS memories_fts USING fts5(tokens,tokenize='unicode61');

CREATE TABLE IF NOT EXISTS memory_embeddings (
 memory_id TEXT PRIMARY KEY REFERENCES memories(id), sparse BLOB NOT NULL,
 model TEXT NOT NULL DEFAULT '', dense BLOB
);
CREATE TABLE IF NOT EXISTS memory_entities (
 memory_id TEXT REFERENCES memories(id), entity TEXT, PRIMARY KEY(memory_id,entity)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS mentions ON memory_entities(entity,memory_id);
CREATE TABLE IF NOT EXISTS memory_edges (
 memory_id TEXT REFERENCES memories(id), src TEXT, dst TEXT, weight INTEGER NOT NULL,
 PRIMARY KEY(memory_id,src,dst)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS revoked (scope TEXT, owner TEXT, PRIMARY KEY(scope,owner));
CREATE TABLE IF NOT EXISTS actors (agent TEXT, project TEXT, PRIMARY KEY(agent,project));
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY,value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS jobs (
 seq INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE,
 kind TEXT NOT NULL, agent TEXT NOT NULL, project TEXT NOT NULL,
 payload TEXT NOT NULL, due INTEGER NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
 lease TEXT NOT NULL DEFAULT '', state TEXT NOT NULL DEFAULT 'queued', created INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS pending ON jobs(state,due);
CREATE TABLE IF NOT EXISTS budget (bucket TEXT PRIMARY KEY, tokens INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS dream_runs (
 id TEXT PRIMARY KEY,scope TEXT NOT NULL,owner TEXT NOT NULL,at INTEGER NOT NULL,
 reason TEXT NOT NULL,changes TEXT NOT NULL,rolled_back INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS dream_history ON dream_runs(scope,owner,at DESC);
CREATE TABLE IF NOT EXISTS watch_state (
 key TEXT PRIMARY KEY, value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS watch_messages (
 id TEXT PRIMARY KEY, topic_id TEXT NOT NULL, rowid INTEGER NOT NULL,
 state TEXT NOT NULL, checked INTEGER NOT NULL DEFAULT 0, added INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS watch_messages_pending ON watch_messages(state,checked,rowid);
CREATE INDEX IF NOT EXISTS watch_messages_rowid ON watch_messages(rowid);
CREATE TABLE IF NOT EXISTS watch_topics (
 topic_id TEXT PRIMARY KEY, archived_at TEXT NOT NULL DEFAULT ''
);
PRAGMA user_version=1;
