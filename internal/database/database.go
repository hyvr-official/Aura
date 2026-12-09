package database

import (
	"database/sql"
	"fmt"
	"strings"

	_ "modernc.org/sqlite"
)

func Open(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(10000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return db, nil
}

func migrate(db *sql.DB) error {
	if err := renameTable(db, "projects", "compose"); err != nil {
		return err
	}
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS backups (
			id               INTEGER PRIMARY KEY AUTOINCREMENT,
			name             TEXT     NOT NULL,
			frequency        TEXT     NOT NULL,
			run_time         TEXT     NOT NULL DEFAULT '00:00',
			source           TEXT     NOT NULL,
			source_folder    TEXT     NOT NULL DEFAULT '',
			limit_enabled    INTEGER  NOT NULL DEFAULT 0,
			limit_count      INTEGER  NOT NULL DEFAULT 0,
			s3_access_key    TEXT     NOT NULL DEFAULT '',
			s3_secret        TEXT     NOT NULL DEFAULT '',
			s3_region        TEXT     NOT NULL DEFAULT '',
			s3_bucket        TEXT     NOT NULL DEFAULT '',
			s3_storage_class TEXT     NOT NULL DEFAULT '',
			local_path       TEXT     NOT NULL DEFAULT '',
			pre_run_enabled  INTEGER  NOT NULL DEFAULT 0,
			pre_run_script   TEXT     NOT NULL DEFAULT '',
			active           INTEGER  NOT NULL DEFAULT 1,
			created_at      DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at       DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);

		CREATE TABLE IF NOT EXISTS backup_paths (
			id        INTEGER PRIMARY KEY AUTOINCREMENT,
			backup_id INTEGER NOT NULL,
			path      TEXT    NOT NULL,
			position  INTEGER NOT NULL DEFAULT 0
		);

		CREATE INDEX IF NOT EXISTS idx_backup_paths_backup_id ON backup_paths (backup_id, position);

		CREATE TABLE IF NOT EXISTS backup_runs (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			backup_id   INTEGER  NOT NULL,
			trigger     TEXT     NOT NULL,
			status      TEXT     NOT NULL,
			file_path   TEXT     NOT NULL DEFAULT '',
			file_size   INTEGER  NOT NULL DEFAULT 0,
			log         TEXT     NOT NULL DEFAULT '',
			started_at  DATETIME NOT NULL,
			finished_at DATETIME
		);

		CREATE INDEX IF NOT EXISTS idx_backup_runs_backup_id ON backup_runs (backup_id, id);

		CREATE TABLE IF NOT EXISTS repositories (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			name           TEXT     NOT NULL,
			url            TEXT     NOT NULL,
			path           TEXT     NOT NULL,
			public_key     TEXT     NOT NULL DEFAULT '',
			private_key    TEXT     NOT NULL DEFAULT '',
			last_action    TEXT     NOT NULL DEFAULT '',
			last_output    TEXT     NOT NULL DEFAULT '',
			last_action_at DATETIME,
			created_at     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);

		CREATE TABLE IF NOT EXISTS compose (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			name           TEXT     NOT NULL,
			type           TEXT     NOT NULL,
			path           TEXT     NOT NULL DEFAULT '',
			repository_id  INTEGER  NOT NULL DEFAULT 0,
			last_action    TEXT     NOT NULL DEFAULT '',
			last_folder    TEXT     NOT NULL DEFAULT '',
			last_output    TEXT     NOT NULL DEFAULT '',
			last_action_at DATETIME,
			created_at     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);

		CREATE TABLE IF NOT EXISTS registries (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			name           TEXT     NOT NULL DEFAULT '',
			type           TEXT     NOT NULL DEFAULT '',
			visibility     TEXT     NOT NULL DEFAULT 'private',
			url            TEXT     NOT NULL DEFAULT '',
			username       TEXT     NOT NULL DEFAULT '',
			password       TEXT     NOT NULL DEFAULT '',
			aws_region     TEXT     NOT NULL DEFAULT '',
			aws_access_key TEXT     NOT NULL DEFAULT '',
			aws_secret_key TEXT     NOT NULL DEFAULT '',
			created_at     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);

		CREATE TABLE IF NOT EXISTS console_commands (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			name       TEXT     NOT NULL DEFAULT '',
			command    TEXT     NOT NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);

		CREATE TABLE IF NOT EXISTS webhooks (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			name       TEXT     NOT NULL,
			token      TEXT     NOT NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);

		CREATE UNIQUE INDEX IF NOT EXISTS idx_webhooks_token ON webhooks (token);

		CREATE TABLE IF NOT EXISTS webhook_tasks (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			webhook_id    INTEGER  NOT NULL,
			type          TEXT     NOT NULL,
			position      INTEGER  NOT NULL DEFAULT 0,
			commands      TEXT     NOT NULL DEFAULT '',
			repository_id INTEGER  NOT NULL DEFAULT 0,
			container     TEXT     NOT NULL DEFAULT '',
			state         TEXT     NOT NULL DEFAULT '',
			image         TEXT     NOT NULL DEFAULT '',
			compose_id    INTEGER  NOT NULL DEFAULT 0,
			compose_folder TEXT    NOT NULL DEFAULT '',
			created_at    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);

		CREATE INDEX IF NOT EXISTS idx_webhook_tasks_webhook_id ON webhook_tasks (webhook_id, position);

		CREATE TABLE IF NOT EXISTS webhook_runs (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			webhook_id  INTEGER  NOT NULL,
			status      TEXT     NOT NULL,
			log         TEXT     NOT NULL DEFAULT '',
			remote_addr TEXT     NOT NULL DEFAULT '',
			received_at DATETIME NOT NULL,
			started_at  DATETIME,
			finished_at DATETIME
		);

		CREATE INDEX IF NOT EXISTS idx_webhook_runs_webhook_id ON webhook_runs (webhook_id, id);

		CREATE TABLE IF NOT EXISTS sessions (
			token      TEXT    PRIMARY KEY,
			expires_at INTEGER NOT NULL
		);

		CREATE TABLE IF NOT EXISTS settings (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);
	`)
	if err != nil {
		return err
	}
	if err := renameColumn(db, "backups", "s3_folder", "source_folder"); err != nil {
		return err
	}
	for _, column := range []string{"path", "status"} {
		if err := dropColumn(db, "backups", column); err != nil {
			return err
		}
	}
	if _, err := db.Exec("DROP TABLE IF EXISTS project_webhook_logs"); err != nil {
		return err
	}
	if _, err := db.Exec("DROP TABLE IF EXISTS repository_webhook_logs"); err != nil {
		return err
	}
	for _, column := range []string{"webhook_token", "post_pull_commands"} {
		if err := dropColumn(db, "repositories", column); err != nil {
			return err
		}
	}
	if err := addColumns(db, "repositories", []string{
		"visibility TEXT NOT NULL DEFAULT 'private'",
	}); err != nil {
		return err
	}
	for _, column := range []string{"url", "visibility", "public_key", "private_key", "webhook_token", "post_pull_commands"} {
		if err := dropColumn(db, "compose", column); err != nil {
			return err
		}
	}
	if err := addColumns(db, "compose", []string{
		"repository_id INTEGER NOT NULL DEFAULT 0",
		"deploy_commands TEXT NOT NULL DEFAULT ''",
		"down_commands TEXT NOT NULL DEFAULT ''",
	}); err != nil {
		return err
	}
	if err := addColumns(db, "webhook_tasks", []string{
		"image TEXT NOT NULL DEFAULT ''",
		"compose_id INTEGER NOT NULL DEFAULT 0",
		"compose_folder TEXT NOT NULL DEFAULT ''",
	}); err != nil {
		return err
	}
	if err := addColumns(db, "backups", []string{
		"source_folder TEXT NOT NULL DEFAULT ''",
		"limit_enabled INTEGER NOT NULL DEFAULT 0",
		"limit_count INTEGER NOT NULL DEFAULT 0",
		"s3_access_key TEXT NOT NULL DEFAULT ''",
		"s3_secret TEXT NOT NULL DEFAULT ''",
		"s3_region TEXT NOT NULL DEFAULT ''",
		"s3_bucket TEXT NOT NULL DEFAULT ''",
		"s3_storage_class TEXT NOT NULL DEFAULT ''",
		"local_path TEXT NOT NULL DEFAULT ''",
		"pre_run_enabled INTEGER NOT NULL DEFAULT 0",
		"pre_run_script TEXT NOT NULL DEFAULT ''",
		"run_time TEXT NOT NULL DEFAULT '00:00'",
		"active INTEGER NOT NULL DEFAULT 1",
	}); err != nil {
		return err
	}
	_, err = db.Exec(`UPDATE backups SET local_path = CASE WHEN local_path LIKE '%/' THEN local_path ELSE local_path || '/' END || source_folder, source_folder = '' WHERE source = 'local' AND source_folder != ''`)
	return err
}

func columnNames(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query("SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	existing := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		existing[name] = true
	}
	return existing, rows.Err()
}

func tableExists(db *sql.DB, name string) (bool, error) {
	var exists bool
	err := db.QueryRow("SELECT COUNT(*) > 0 FROM sqlite_master WHERE type = 'table' AND name = ?", name).Scan(&exists)
	return exists, err
}

func renameTable(db *sql.DB, from, to string) error {
	fromExists, err := tableExists(db, from)
	if err != nil {
		return err
	}
	toExists, err := tableExists(db, to)
	if err != nil {
		return err
	}
	if !fromExists || toExists {
		return nil
	}
	_, err = db.Exec(fmt.Sprintf("ALTER TABLE %s RENAME TO %s", from, to))
	return err
}

func renameColumn(db *sql.DB, table, from, to string) error {
	existing, err := columnNames(db, table)
	if err != nil {
		return err
	}
	if !existing[from] || existing[to] {
		return nil
	}
	_, err = db.Exec(fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s", table, from, to))
	return err
}

func dropColumn(db *sql.DB, table, column string) error {
	existing, err := columnNames(db, table)
	if err != nil {
		return err
	}
	if !existing[column] {
		return nil
	}
	_, err = db.Exec(fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s", table, column))
	return err
}

func addColumns(db *sql.DB, table string, defs []string) error {
	existing, err := columnNames(db, table)
	if err != nil {
		return err
	}
	for _, def := range defs {
		if existing[strings.Fields(def)[0]] {
			continue
		}
		if _, err := db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s", table, def)); err != nil {
			return err
		}
	}
	return nil
}
