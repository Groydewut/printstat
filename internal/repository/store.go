package repository

import (
	"context"
	"fmt"

	"printstat/internal/config"
)

// OpenStore открывает хранилище выбранного драйвера без проверки доступности:
// sqlite (по умолчанию) — локальный файл, postgres — пул pgxpool.
// Готовность (ping + миграции) проверяется через Store.EnsureReady.
func OpenStore(ctx context.Context, cfg config.DatabaseConfig) (Store, error) {
	switch cfg.DriverName() {
	case config.DatabaseDriverSQLite:
		return OpenSQLite(ctx, cfg)
	case config.DatabaseDriverPostgres:
		return Open(ctx, cfg)
	default:
		return nil, fmt.Errorf("repository: неизвестный драйвер БД %q (ожидается sqlite или postgres)", cfg.Driver)
	}
}
