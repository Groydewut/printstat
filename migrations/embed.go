// Package migrations содержит встроенные SQL-миграции PrintStat.
package migrations

import "embed"

// FS — все файлы *.sql (PostgreSQL — в корне, SQLite — в sqlite/), встроенные в бинарник.
//
//go:embed *.sql sqlite/*.sql
var FS embed.FS
