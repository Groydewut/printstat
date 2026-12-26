//go:build !windows

package main

import (
	"fmt"
	"os"
)

// fatal выводит сообщение об ошибке запуска в stderr.
func fatal(title, message string) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", title, message)
}
