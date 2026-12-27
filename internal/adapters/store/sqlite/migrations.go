package sqlite

// migrations run in order, each once; their index is recorded in schema_version.
var migrations = []string{
	`CREATE TABLE apps (
		id TEXT PRIMARY KEY, cluster TEXT NOT NULL, namespace TEXT NOT NULL, name TEXT NOT NULL,
		clone_url TEXT NOT NULL, web_url TEXT NOT NULL, template TEXT NOT NULL, template_version TEXT NOT NULL,
		created_by TEXT NOT NULL, created_at TEXT NOT NULL, functions TEXT NOT NULL DEFAULT '[]');
	CREATE INDEX apps_ns ON apps(cluster, namespace);
	CREATE TABLE sessions (
		id TEXT PRIMARY KEY, app_id TEXT NOT NULL, owner TEXT NOT NULL, status TEXT NOT NULL,
		workspace_url TEXT NOT NULL, workspace_token TEXT NOT NULL, draft_head TEXT NOT NULL,
		created_at TEXT NOT NULL, last_seen TEXT NOT NULL);
	CREATE INDEX sessions_app ON sessions(app_id, status);
	CREATE TABLE locks (app_id TEXT PRIMARY KEY, session_id TEXT NOT NULL, owner TEXT NOT NULL, expires_at TEXT NOT NULL);
	CREATE TABLE rounds (
		session_id TEXT NOT NULL, n INTEGER NOT NULL, request TEXT NOT NULL, status TEXT NOT NULL,
		summary TEXT NOT NULL, commit_sha TEXT NOT NULL, reason TEXT NOT NULL, started_at TEXT NOT NULL, ended_at TEXT,
		PRIMARY KEY (session_id, n));
	CREATE TABLE events (
		session_id TEXT NOT NULL, seq INTEGER NOT NULL, type TEXT NOT NULL, data TEXT NOT NULL, at TEXT NOT NULL,
		PRIMARY KEY (session_id, seq));
	CREATE TABLE overlay (
		session_id TEXT NOT NULL, path TEXT NOT NULL, content BLOB, deleted INTEGER NOT NULL,
		PRIMARY KEY (session_id, path));
	CREATE TABLE publishes (
		id TEXT PRIMARY KEY, app_id TEXT NOT NULL, kind TEXT NOT NULL, commit_sha TEXT NOT NULL, phase TEXT NOT NULL,
		message TEXT NOT NULL, started_by TEXT NOT NULL, started_at TEXT NOT NULL, updated_at TEXT NOT NULL);
	CREATE INDEX publishes_app ON publishes(app_id, started_at);`,
	// 2: the studio process that holds the Store (instance.Claim).
	`CREATE TABLE instance (id INTEGER PRIMARY KEY CHECK (id = 1), holder TEXT NOT NULL);
	INSERT INTO instance VALUES (1, '');`,
	// 3: an app's delete (ports.AppDeletion as JSON; '' while the app is active).
	`ALTER TABLE apps ADD COLUMN deletion TEXT NOT NULL DEFAULT '';`,
	// 4: names the app's data directory (ports.App.DataID; '' for older apps).
	`ALTER TABLE apps ADD COLUMN data_id TEXT NOT NULL DEFAULT '';`,
}
