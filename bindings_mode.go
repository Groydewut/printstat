//go:build bindings

package main

import (
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"

	"printstat/internal/app"
)

// bindingsMode сообщает, что бинарник собран Wails CLI с тегом bindings
// только для генерации JS/TS-биндингов (wails build / wails dev).
func bindingsMode() bool { return true }

// runBindingsGeneration отдаёт Wails описание биндингов, не загружая
// конфигурацию, не открывая лог-файлы и не обращаясь к БД:
// wails.Run под тегом bindings лишь печатает описание методов и выходит.
func runBindingsGeneration() int {
	if err := wails.Run(&options.App{Bind: []any{app.NewBindings(nil)}}); err != nil {
		return 1
	}
	return 0
}
