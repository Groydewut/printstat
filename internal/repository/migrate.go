package repository

import (
	"context"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"printstat/migrations"
)

// migrationLockKey — произвольный стабильный ключ pg_advisory_xact_lock.
const migrationLockKey int64 = 0x5052494e54535441 // "PRINTSTA"

const createSchemaMigrationsSQL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    BIGINT      PRIMARY KEY,
    name       TEXT        NOT NULL,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
)`

type migration struct {
	version int64
	name    string
	sql     string
}

// loadMigrations читает встроенные *.sql и сортирует их по версии.
// Имя файла: <version>_<name>.sql, например 001_init.sql.
func loadMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		return nil, fmt.Errorf("repository: read embedded migrations: %w", err)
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
			return nil, fmt.Errorf("repository: migration %q must be named <version>_<name>.sql", entry.Name())
		}
		version, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || version <= 0 {
			return nil, fmt.Errorf("repository: migration %q has invalid version %q", entry.Name(), parts[0])
		}
		if prev, ok := seen[version]; ok {
			return nil, fmt.Errorf("repository: duplicate migration version %d (%q and %q)", version, prev, entry.Name())
		}
		seen[version] = entry.Name()

		body, err := migrations.FS.ReadFile(entry.Name())
		if err != nil {
			return nil, fmt.Errorf("repository: read migration %q: %w", entry.Name(), err)
		}
		migs = append(migs, migration{
			version: version,
			name:    parts[1],
			sql:     string(body),
		})
	}
	if len(migs) == 0 {
		return nil, fmt.Errorf("repository: no embedded migrations found")
	}
	sort.Slice(migs, func(i, j int) bool { return migs[i].version < migs[j].version })
	return migs, nil
}

// Migrate применяет неприменённые миграции.
//
// Все ожидающие миграции выполняются в одной транзакции под
// pg_advisory_xact_lock: параллельные экземпляры приложения не будут
// накатывать схему одновременно, а при ошибке откатятся все изменения.
// SQL-файлы не должны содержать BEGIN/COMMIT.
func Migrate(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	migs, err := loadMigrations()
	if err != nil {
		return 0, err
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("repository: begin migration tx: %w", err)
	}
	defer rollbackTx(tx)

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, migrationLockKey); err != nil {
		return 0, fmt.Errorf("repository: acquire migration lock: %w", err)
	}
	if _, err := tx.Exec(ctx, createSchemaMigrationsSQL); err != nil {
		return 0, fmt.Errorf("repository: create schema_migrations: %w", err)
	}

	rows, err := tx.Query(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return 0, fmt.Errorf("repository: read schema_migrations: %w", err)
	}
	applied := make(map[int64]bool, len(migs))
	for rows.Next() {
		var version int64
		if err := rows.Scan(&version); err != nil {
			rows.Close()
			return 0, fmt.Errorf("repository: scan schema_migrations: %w", err)
		}
		applied[version] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("repository: iterate schema_migrations: %w", err)
	}

	count := 0
	for _, m := range migs {
		if applied[m.version] {
			continue
		}
		// Нет аргументов => pgx использует simple protocol, что позволяет
		// выполнить несколько SQL-команд из одного файла.
		if _, err := tx.Exec(ctx, m.sql); err != nil {
			return 0, fmt.Errorf("repository: apply migration %03d_%s: %w", m.version, m.name, err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO schema_migrations (version, name) VALUES ($1, $2)`,
			m.version, m.name,
		); err != nil {
			return 0, fmt.Errorf("repository: record migration %03d_%s: %w", m.version, m.name, err)
		}
		count++
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("repository: commit migrations: %w", err)
	}
	return count, nil
}

// rollbackTx откатывает транзакцию, если она ещё открыта.
// Использует отдельный контекст, чтобы откат сработал и при отменённом ctx.
func rollbackTx(tx pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = tx.Rollback(ctx)
}
