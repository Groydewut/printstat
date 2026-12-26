package logging

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"printstat/internal/config"
)

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func TestNewFileLoggerWritesJSONAndFiltersLevel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "logs", "printstat.log")
	cfg := config.LoggingConfig{
		Level:      "info",
		Console:    false,
		File:       path,
		MaxSizeMB:  1,
		MaxBackups: 1,
		MaxAgeDays: 1,
	}
	logger, closer, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	logger.Debug().Msg("debug-hidden")
	logger.Info().Str("k", "v").Msg("info-visible")
	logger.Warn().Msg("warn-visible")
	if err := closer.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	lines := readLines(t, path)
	if len(lines) != 2 {
		t.Fatalf("log lines = %d, want 2: %v", len(lines), lines)
	}
	for i, want := range []struct{ level, msg string }{{"info", "info-visible"}, {"warn", "warn-visible"}} {
		var rec map[string]any
		if err := json.Unmarshal([]byte(lines[i]), &rec); err != nil {
			t.Fatalf("line %d is not JSON: %v (%q)", i, err, lines[i])
		}
		if rec["level"] != want.level || rec["message"] != want.msg {
			t.Fatalf("line %d = level %v message %v, want %s/%s", i, rec["level"], rec["message"], want.level, want.msg)
		}
		if _, ok := rec["time"]; !ok {
			t.Fatalf("line %d has no time field: %v", i, rec)
		}
	}
}

func TestNewLevels(t *testing.T) {
	path := filepath.Join(t.TempDir(), "l.log")
	logger, closer, err := New(config.LoggingConfig{Level: "error", File: path})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	logger.Warn().Msg("skip-me")
	logger.Error().Msg("keep-me")
	_ = closer.Close()

	lines := readLines(t, path)
	if len(lines) != 1 || !strings.Contains(lines[0], "keep-me") || strings.Contains(lines[0], "skip-me") {
		t.Fatalf("unexpected log output: %v", lines)
	}
}

func TestNewNoOutputs(t *testing.T) {
	logger, closer, err := New(config.LoggingConfig{Level: "debug"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	logger.Error().Msg("nowhere")
	if closer == nil {
		t.Fatal("closer is nil")
	}
	if err := closer.Close(); err != nil {
		t.Fatalf("Close no-op: %v", err)
	}
}

func TestNewInvalidLevelAndDirectory(t *testing.T) {
	if _, _, err := New(config.LoggingConfig{Level: "verbose"}); err == nil {
		t.Fatal("expected error for invalid level")
	}
	if _, _, err := New(config.LoggingConfig{Level: ""}); err == nil {
		t.Fatal("expected error for empty level")
	}

	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := New(config.LoggingConfig{Level: "info", File: filepath.Join(blocker, "sub", "x.log")}); err == nil {
		t.Fatal("expected error when log directory cannot be created")
	}
}
