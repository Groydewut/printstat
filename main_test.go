package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/wailsapp/wails/v2/pkg/logger"

	"printstat/internal/config"
)

func TestWailsLogLevel(t *testing.T) {
	cases := map[string]logger.LogLevel{
		"debug":   logger.DEBUG,
		"DEBUG":   logger.DEBUG,
		"info":    logger.INFO,
		"warn":    logger.WARNING,
		"warning": logger.INFO,
		"error":   logger.ERROR,
		"":        logger.INFO,
		"trace":   logger.INFO,
	}
	for in, want := range cases {
		if got := wailsLogLevel(in); got != want {
			t.Errorf("wailsLogLevel(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestResolveConfigPathFlagAndEnv(t *testing.T) {
	dir := t.TempDir()
	custom := filepath.Join(dir, "custom.yaml")
	envPath := filepath.Join(dir, "env.yaml")
	t.Setenv("PRINTSTAT_CONFIG", "")

	got, created, err := resolveConfigPath(custom)
	if err != nil {
		t.Fatalf("resolveConfigPath(flag): %v", err)
	}
	if created {
		t.Fatal("resolveConfigPath(flag): created = true, want false")
	}
	if want, _ := filepath.Abs(custom); got != want {
		t.Fatalf("flag: got %q, want %q", got, want)
	}

	t.Setenv("PRINTSTAT_CONFIG", envPath)
	got, created, err = resolveConfigPath("")
	if err != nil {
		t.Fatalf("resolveConfigPath(env): %v", err)
	}
	if created {
		t.Fatal("resolveConfigPath(env): created = true, want false")
	}
	if want, _ := filepath.Abs(envPath); got != want {
		t.Fatalf("env: got %q, want %q", got, want)
	}

	// Флаг имеет приоритет над переменной окружения.
	got, created, err = resolveConfigPath(custom)
	if err != nil {
		t.Fatalf("resolveConfigPath(flag+env): %v", err)
	}
	if created {
		t.Fatal("resolveConfigPath(flag+env): created = true, want false")
	}
	if want, _ := filepath.Abs(custom); got != want {
		t.Fatalf("flag+env: got %q, want %q", got, want)
	}

	// Переменные окружения раскрываются в пути из флага.
	t.Setenv("PRINTSTAT_CFG_DIR", dir)
	got, created, err = resolveConfigPath("$PRINTSTAT_CFG_DIR/expanded.yaml")
	if err != nil {
		t.Fatalf("resolveConfigPath(expand): %v", err)
	}
	if created {
		t.Fatal("resolveConfigPath(expand): created = true, want false")
	}
	if want, _ := filepath.Abs(filepath.Join(dir, "expanded.yaml")); got != want {
		t.Fatalf("expand: got %q, want %q", got, want)
	}
}

func TestResolveConfigPathFallsBackToExistingCandidate(t *testing.T) {
	t.Setenv("PRINTSTAT_CONFIG", "")
	dir := t.TempDir()
	// Один из кандидатов (рабочий каталог) содержит config.yaml.
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, []byte("app: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	got, created, err := resolveConfigPath("")
	if err != nil {
		t.Fatalf("resolveConfigPath: %v", err)
	}
	if created {
		t.Fatal("resolveConfigPath(существующий config.yaml): created = true, want false")
	}
	// Путь рядом с тестовым бинарником может существовать, но в этом каталоге
	// config.yaml точно есть только один из кандидатов — в dir.
	if !strings.HasSuffix(got, "config.yaml") {
		t.Fatalf("неожиданный путь конфигурации: %q", got)
	}
	if st, err := os.Stat(got); err != nil || st.IsDir() {
		t.Fatalf("resolveConfigPath вернул несуществующий файл %q: %v", got, err)
	}
}

func TestResolveConfigPathCreatesDefaultOnFirstRun(t *testing.T) {
	t.Setenv("PRINTSTAT_CONFIG", "")
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "xdg"))
	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "local"))
	emptyWD := filepath.Join(tmp, "emptywd")
	if err := os.MkdirAll(emptyWD, 0o755); err != nil {
		t.Fatal(err)
	}
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(emptyWD); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	path, createDefault, err := resolveConfigPath("")
	if err != nil {
		t.Fatalf("resolveConfigPath(): %v", err)
	}
	if !createDefault {
		t.Skipf("рядом с тестовым бинарником найден config.yaml: %s", path)
	}
	wantPath, err := config.DefaultConfigPath()
	if err != nil {
		t.Fatalf("DefaultConfigPath(): %v", err)
	}
	if path != wantPath {
		t.Fatalf("resolveConfigPath() = %q, want %q", path, wantPath)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("resolveConfigPath не должен создавать файл сам: stat err = %v", err)
	}

	created, err := config.EnsureDefaultConfig(path, defaultConfigYAML)
	if err != nil || !created {
		t.Fatalf("EnsureDefaultConfig() = (%v, %v), want (true, nil)", created, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != string(defaultConfigYAML) {
		t.Fatalf("созданный конфиг не совпадает со встроенным (err=%v, len=%d)", err, len(data))
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load(созданный конфиг): %v", err)
	}
	if cfg.Database.DriverName() != config.DatabaseDriverSQLite {
		t.Errorf("driver = %q, want sqlite", cfg.Database.DriverName())
	}
	if cfg.Database.Password != "" {
		t.Errorf("пароль по умолчанию должен быть пустым, получено %q", cfg.Database.Password)
	}
	wantDataDir := filepath.Join(tmp, "xdg", "printstat")
	if runtime.GOOS == "windows" {
		wantDataDir = filepath.Join(tmp, "local", "PrintStat")
	}
	if err := os.MkdirAll(wantDataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if cfg.App.DataDir != wantDataDir {
		t.Errorf("DataDir = %q, want %q", cfg.App.DataDir, wantDataDir)
	}
	if cfg.Database.Path != filepath.Join(wantDataDir, "printstat.db") {
		t.Errorf("Database.Path = %q", cfg.Database.Path)
	}
}

func TestConfigLoadErrorHint(t *testing.T) {
	notFound := fmt.Errorf("config: read %q: %w", "/tmp/missing.yaml", os.ErrNotExist)
	msg := configLoadError(notFound, true)
	if !strings.Contains(msg, "файл не найден") || !strings.Contains(msg, "уберите -config/PRINTSTAT_CONFIG") {
		t.Fatalf("configLoadError(explicit, not found) = %q", msg)
	}
	if got := configLoadError(notFound, false); strings.Contains(got, "файл не найден") {
		t.Errorf("configLoadError(implicit, not found) = %q, подсказка не нужна", got)
	}
	invalid := errors.New("app.timezone: unknown time zone")
	if got := configLoadError(invalid, true); got != invalid.Error() {
		t.Errorf("configLoadError(invalid) = %q, want %q", got, invalid.Error())
	}
}

func TestEmbeddedDefaultConfigMatchesDefaults(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "xdg"))
	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "local"))
	t.Setenv("PRINTSTAT_DB_PASSWORD", "")

	path := filepath.Join(tmp, "cfgdir", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, defaultConfigYAML, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load(встроенный config.yaml): %v", err)
	}
	want := config.Default()
	want.App.DataDir = got.App.DataDir
	want.Database.Path = filepath.Join(got.App.DataDir, "printstat.db")
	want.Logging.File = filepath.Join(got.App.DataDir, "logs", "printstat.log")
	want.Resilience.SpillFile = filepath.Join(got.App.DataDir, "state", "pending_events.jsonl")
	want.Collector.EventLog.BookmarkFile = filepath.Join(got.App.DataDir, "state", "eventlog.bookmark")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("встроенный config.yaml расходится с config.Default():\ngot:  %+v\nwant: %+v", got, want)
	}
}

func TestWebviewDataDir(t *testing.T) {
	cfg := config.Default()
	cfg.App.DataDir = filepath.Join(t.TempDir(), "data")
	got := webviewDataDir(cfg, zerolog.Nop())
	want := filepath.Join(cfg.App.DataDir, "webview2")
	if got != want {
		t.Fatalf("webviewDataDir = %q, want %q", got, want)
	}
	if st, err := os.Stat(got); err != nil || !st.IsDir() {
		t.Fatalf("каталог WebView2 не создан: %v", err)
	}

	// Если родительский путь — файл, возвращается "" (откат на путь Wails).
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.App.DataDir = filepath.Join(blocker, "sub")
	if got := webviewDataDir(cfg, zerolog.Nop()); got != "" {
		t.Fatalf("при ошибке создания ожидалось \"\", получено %q", got)
	}
}

func TestRunVersionFlag(t *testing.T) {
	oldVersion := version
	version = "9.9.9"
	t.Cleanup(func() { version = oldVersion })

	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	code := run([]string{"-version"})
	_ = w.Close()
	os.Stdout = oldStdout
	out, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 {
		t.Fatalf("run(-version) = %d, want 0", code)
	}
	if got, want := string(out), "PrintStat 9.9.9\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}
