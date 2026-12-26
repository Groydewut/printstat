package repository

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"

	"printstat/migrations"
)

const sqliteMigrationsDir = "sqlite"

const createSQLiteSchemaMigrationsSQL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    INTEGER PRIMARY KEY,
    name       TEXT    NOT NULL,
    applied_at INTEGER NOT NULL
)`

// loadSQLiteMigrations читает встроенные миграции migrations/sqlite/*.sql.
// Имя файла: <version>_<name>.sql.
func loadSQLiteMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrations.FS, sqliteMigrationsDir)
	if err != nil {
		return nil, fmt.Errorf("repository: read embedded sqlite migrations: %w", err)
	}

	migs := make([]migration, 0, len(entries))
	seen := make(map[int64]string, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		base := strings.TrimSuffix(entry.Name(), ".sql")
		parts := strings.SplitN(base, "_", 2)
		if len(parts) != 2 || parts[1] == "" {
			return nil, fmt.Errorf("repository: sqlite migration %q must be named <version>_<name>.sql", entry.Name())
		}
		version, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || version <= 0 {
			return nil, fmt.Errorf("repository: sqlite migration %q has invalid version %q", entry.Name(), parts[0])
		}
		if prev, ok := seen[version]; ok {
			return nil, fmt.Errorf("repository: duplicate sqlite migration version %d (%q and %q)", version, prev, entry.Name())
		}
		seen[version] = entry.Name()

		body, err := migrations.FS.ReadFile(sqliteMigrationsDir + "/" + entry.Name())
		if err != nil {
			return nil, fmt.Errorf("repository: read sqlite migration %q: %w", entry.Name(), err)
		}
		migs = append(migs, migration{
			version: version,
			name:    parts[1],
			sql:     string(body),
		})
	}
	if len(migs) == 0 {
		return nil, fmt.Errorf("repository: no embedded sqlite migrations found")
	}
	sort.Slice(migs, func(i, j int) bool { return migs[i].version < migs[j].version })
	return migs, nil
}

// MigrateSQLite применяет неприменённые встроенные миграции SQLite.
//
// Все ожидающие миграции выполняются в одной транзакции BEGIN IMMEDIATE
// (DSN задаёт _txlock=immediate), поэтому параллельные подключения не
// накатывают схему одновременно, а при ошибке откатываются все изменения.
// SQL-файлы не должны содержать BEGIN/COMMIT.
func MigrateSQLite(ctx context.Context, db *sql.DB) (int, error) {
	if db == nil {
		return 0, fmt.Errorf("repository: migrate sqlite: nil db")
	}
	migs, err := loadSQLiteMigrations()
	if err != nil {
		return 0, err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("repository: begin sqlite migration tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, createSQLiteSchemaMigrationsSQL); err != nil {
		return 0, fmt.Errorf("repository: create sqlite schema_migrations: %w", err)
	}

	rows, err := tx.QueryContext(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return 0, fmt.Errorf("repository: read sqlite schema_migrations: %w", err)
	}
	applied := make(map[int64]bool, len(migs))
	for rows.Next() {
		var version int64
		if err := rows.Scan(&version); err != nil {
			rows.Close()
			return 0, fmt.Errorf("repository: scan sqlite schema_migrations: %w", err)
		}
		applied[version] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("repository: iterate sqlite schema_migrations: %w", err)
	}
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("repository: close sqlite schema_migrations: %w", err)
	}

	count := 0
	for _, m := range migs {
		if applied[m.version] {
			continue
		}
		if _, err := tx.ExecContext(ctx, m.sql); err != nil {
			return 0, fmt.Errorf("repository: apply sqlite migration %03d_%s: %w", m.version, m.name, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			m.version, m.name, nowMicro(),
		); err != nil {
			return 0, fmt.Errorf("repository: record sqlite migration %03d_%s: %w", m.version, m.name, err)
		}
		count++
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("repository: commit sqlite migrations: %w", err)
	}
	return count, nil
}
