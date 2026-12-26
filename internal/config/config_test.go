package config

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDefaultIsValid(t *testing.T) {
	if err := Default().Validate(); err != nil {
		t.Fatalf("Default().Validate() = %v, want nil", err)
	}
}

func TestLoadProjectConfig(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmp)
	t.Setenv("LOCALAPPDATA", tmp)
	t.Setenv("PRINTSTAT_DB_PASSWORD", "s3cret")

	cfg, err := Load(filepath.Join("..", "..", "config.yaml"))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	wantDirName := "printstat"
	if runtime.GOOS == "windows" {
		wantDirName = "PrintStat"
	}
	wantDataDir := filepath.Join(tmp, wantDirName)
	if cfg.App.DataDir != wantDataDir {
		t.Errorf("App.DataDir = %q, want %q", cfg.App.DataDir, wantDataDir)
	}
	if cfg.Database.Password != "s3cret" {
		t.Errorf("Database.Password = %q, want env override", cfg.Database.Password)
	}
	if cfg.Database.Driver != DatabaseDriverSQLite {
		t.Errorf("Database.Driver = %q, want sqlite", cfg.Database.Driver)
	}
	if got, want := cfg.Database.Path, filepath.Join(wantDataDir, "printstat.db"); got != want {
		t.Errorf("Database.Path = %q, want %q", got, want)
	}
	if cfg.Database.MaxConns != 10 || cfg.Database.AutoMigrate != true {
		t.Errorf("unexpected database defaults: %+v", cfg.Database)
	}
	if got, want := cfg.Logging.File, filepath.Join(wantDataDir, "logs", "printstat.log"); got != want {
		t.Errorf("Logging.File = %q, want %q", got, want)
	}
	if got, want := cfg.Resilience.SpillFile, filepath.Join(wantDataDir, "state", "pending_events.jsonl"); got != want {
		t.Errorf("Resilience.SpillFile = %q, want %q", got, want)
	}
	if got, want := cfg.Collector.EventLog.BookmarkFile, filepath.Join(wantDataDir, "state", "eventlog.bookmark"); got != want {
		t.Errorf("BookmarkFile = %q, want %q", got, want)
	}
	if cfg.UI.JobsPageSize != 50 || cfg.Tray.CloseToTray != true {
		t.Errorf("unexpected ui/tray config: %+v / %+v", cfg.UI, cfg.Tray)
	}

	if err := cfg.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs() error = %v", err)
	}
	for _, dir := range []string{
		cfg.App.DataDir,
		filepath.Dir(cfg.Database.Path),
		filepath.Dir(cfg.Logging.File),
		filepath.Dir(cfg.Resilience.SpillFile),
	} {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			t.Errorf("directory %q was not created: %v", dir, err)
		}
	}
}

func TestLoadRejectsUnknownField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	data := []byte("app:\n  name: Test\n  typo_field: 1\n")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "typo_field") {
		t.Fatalf("Load() error = %v, want unknown field error", err)
	}
}

func TestLoadAppliesDefaultsToPartialYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	data := []byte("app:\n  name: Custom\ndatabase:\n  max_conns: 4\n")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.App.Name != "Custom" || cfg.Database.MaxConns != 4 {
		t.Errorf("overrides not applied: %+v / %d", cfg.App, cfg.Database.MaxConns)
	}
	if cfg.Database.Host != "127.0.0.1" || cfg.UI.Width != 1360 || cfg.Logging.File == "" {
		t.Errorf("defaults not applied: %+v / %+v / %+v", cfg.Database, cfg.UI, cfg.Logging)
	}
	if cfg.Database.Driver != DatabaseDriverSQLite {
		t.Errorf("default database driver = %q, want sqlite", cfg.Database.Driver)
	}
	wantDB := filepath.Join(cfg.App.DataDir, "printstat.db")
	if cfg.Database.Path != wantDB {
		t.Errorf("Database.Path = %q, want %q", cfg.Database.Path, wantDB)
	}
}

func TestLoadNormalizesDriverAndResolvesSQLitePath(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "xdg"))
	path := filepath.Join(tmp, "config.yaml")
	absPath := filepath.Join(tmp, "custom dir", "my.sqlite")
	data := []byte("database:\n  driver: \" SQLITE \"\n  path: \"" + filepath.ToSlash(absPath) + "\"\n")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Database.Driver != DatabaseDriverSQLite || cfg.Database.Path != absPath {
		t.Errorf("driver/path = (%q, %q), want (sqlite, %q)", cfg.Database.Driver, cfg.Database.Path, absPath)
	}

	// Относительный путь SQLite разрешается от app.data_dir.
	cfg2Path := filepath.Join(tmp, "relative.yaml")
	data2 := []byte("app:\n  data_dir: \"data\"\ndatabase:\n  path: \"db/local.sqlite\"\n")
	if err := os.WriteFile(cfg2Path, data2, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg2, err := Load(cfg2Path)
	if err != nil {
		t.Fatalf("Load(relative) error = %v", err)
	}
	wantDir := filepath.Join(tmp, "data")
	if cfg2.Database.Path != filepath.Join(wantDir, "db", "local.sqlite") {
		t.Errorf("Database.Path = %q, want %q", cfg2.Database.Path, filepath.Join(wantDir, "db", "local.sqlite"))
	}
}

func TestValidateDatabaseDrivers(t *testing.T) {
	// SQLite не требует параметров PostgreSQL.
	cfg := Default()
	cfg.Database.Host, cfg.Database.Port, cfg.Database.User, cfg.Database.DBName, cfg.Database.SSLMode = "", 0, "", "", "bogus"
	if err := cfg.Validate(); err != nil {
		t.Errorf("sqlite Validate() with empty postgres fields = %v, want nil", err)
	}

	// Пустой путь SQLite — ошибка.
	cfg = Default()
	cfg.Database.Path = "  "
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "database.path") {
		t.Errorf("sqlite Validate(empty path) = %v, want database.path error", err)
	}

	// Неизвестный драйвер.
	cfg = Default()
	cfg.Database.Driver = "oracle"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "database.driver") {
		t.Errorf("Validate(oracle) = %v, want database.driver error", err)
	}

	// PostgreSQL проверяет свои параметры.
	cfg = Default()
	cfg.Database.Driver = DatabaseDriverPostgres
	cfg.Database.Host = ""
	cfg.Database.DBName = ""
	cfg.Database.SSLMode = "weird"
	err := cfg.Validate()
	if err == nil {
		t.Fatal("postgres Validate(invalid fields) = nil, want errors")
	}
	for _, want := range []string{"database.host", "database.dbname", "database.sslmode"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("postgres Validate() error %q does not mention %q", err, want)
		}
	}
	cfg = Default()
	cfg.Database.Driver = DatabaseDriverPostgres
	if err := cfg.Validate(); err != nil {
		t.Errorf("postgres Validate(defaults) = %v, want nil", err)
	}
}

func TestValidateReportsAllErrors(t *testing.T) {
	cfg := Default()
	cfg.Database.MaxConns = 0
	cfg.Database.MinConns = 2
	cfg.App.Timezone = "No/Such_Zone"
	cfg.UI.MinWidth = 2000
	cfg.Collector.EventLog.StartFrom = "yesterday"

	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate() = nil, want errors")
	}
	for _, want := range []string{
		"database.max_conns",
		"database.min_conns",
		"app.timezone",
		"ui.min_width",
		"collector.event_log.start_from",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Validate() error %q does not mention %q", err, want)
		}
	}
}

func TestDefaultConfigPathAndEnsureDefaultConfig(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "xdg"))
	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "local"))

	path, err := DefaultConfigPath()
	if err != nil {
		t.Fatalf("DefaultConfigPath(): %v", err)
	}
	var want string
	if runtime.GOOS == "windows" {
		want = filepath.Join(tmp, "local", "PrintStat", "config.yaml")
	} else {
		want = filepath.Join(tmp, "xdg", "printstat", "config.yaml")
	}
	if path != want {
		t.Fatalf("DefaultConfigPath() = %q, want %q", path, want)
	}

	created, err := EnsureDefaultConfig(path, []byte("app:\n  name: Test\n"))
	if err != nil || !created {
		t.Fatalf("EnsureDefaultConfig(first) = (%v, %v), want (true, nil)", created, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "app:\n  name: Test\n" {
		t.Fatalf("default config content = %q (err %v)", data, err)
	}

	// Повторный вызов не перезаписывает существующий файл.
	again, err := EnsureDefaultConfig(path, []byte("app:\n  name: Other\n"))
	if err != nil || again {
		t.Fatalf("EnsureDefaultConfig(second) = (%v, %v), want (false, nil)", again, err)
	}
	data, _ = os.ReadFile(path)
	if string(data) != "app:\n  name: Test\n" {
		t.Fatalf("existing config was overwritten: %q", data)
	}

	if _, err := EnsureDefaultConfig(filepath.Join(tmp, "empty.yaml"), nil); err == nil {
		t.Error("EnsureDefaultConfig(empty default) = nil error")
	}
	if _, err := EnsureDefaultConfig(tmp, []byte("app: {}\n")); err == nil {
		t.Error("EnsureDefaultConfig(directory path) = nil error")
	}
}

func TestUpdateFileSettingsPreservesCommentsAndOtherFields(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "xdg"))
	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "local"))
	path := filepath.Join(tmp, "config.yaml")
	original := `# заголовок конфигурации
app:
  name: "Мой PrintStat"   # имя приложения
database:
  driver: sqlite
  path: custom.db
  password: keep-me
tray:
  enabled: true
  autostart: false
  close_to_tray: true
notifications:
  enabled: true
`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	wantSettings := UserSettings{
		Autostart:            true,
		TrayEnabled:          false,
		StartMinimized:       true,
		CloseToTray:          false,
		NotificationsEnabled: false,
		CollectorAutoStart:   true, // секции collector в файле ещё нет
	}
	if err := UpdateFileSettings(path, wantSettings); err != nil {
		t.Fatalf("UpdateFileSettings(): %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, keep := range []string{
		"# заголовок конфигурации",
		"# имя приложения",
		"name: \"Мой PrintStat\"",
		"password: keep-me",
		"custom.db",
	} {
		if !strings.Contains(text, keep) {
			t.Errorf("updated YAML lost %q:\n%s", keep, text)
		}
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, want 0600", st.Mode().Perm())
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load(updated): %v\n%s", err, text)
	}
	if got := UserSettingsFromConfig(cfg); got != wantSettings {
		t.Errorf("UserSettingsFromConfig = %+v, want %+v", got, wantSettings)
	}
	if cfg.App.Name != "Мой PrintStat" || cfg.Database.Password != "keep-me" {
		t.Errorf("other fields changed: %+v / %q", cfg.App, cfg.Database.Password)
	}
	wantDataDir := filepath.Join(tmp, "xdg", "printstat")
	if runtime.GOOS == "windows" {
		wantDataDir = filepath.Join(tmp, "local", "PrintStat")
	}
	wantDB := filepath.Join(wantDataDir, "custom.db")
	if cfg.Database.Path != wantDB {
		t.Errorf("Database.Path = %q, want %q", cfg.Database.Path, wantDB)
	}

	// Идемпотентность и отсутствие временных файлов.
	if err := UpdateFileSettings(path, wantSettings); err != nil {
		t.Fatalf("UpdateFileSettings(second): %v", err)
	}
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".config.yaml.tmp-") {
			t.Errorf("остался временный файл %q", e.Name())
		}
	}
}

func TestUpdateFileSettingsErrors(t *testing.T) {
	tmp := t.TempDir()
	var zero UserSettings
	if err := UpdateFileSettings(filepath.Join(tmp, "missing.yaml"), zero); err == nil {
		t.Error("UpdateFileSettings(missing) = nil error")
	}
	if err := UpdateFileSettings("", zero); err == nil {
		t.Error("UpdateFileSettings(empty path) = nil error")
	}

	// Некорректный после обновления конфиг не записывается.
	bad := filepath.Join(tmp, "bad.yaml")
	badData := []byte("app:\n  timezone: No/Such_Zone\n")
	if err := os.WriteFile(bad, badData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpdateFileSettings(bad, zero); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Errorf("UpdateFileSettings(invalid config) = %v, want validation error", err)
	}
	data, _ := os.ReadFile(bad)
	if string(data) != string(badData) {
		t.Errorf("invalid config was modified: %q", data)
	}

	// Корень не маппинг.
	notMap := filepath.Join(tmp, "list.yaml")
	if err := os.WriteFile(notMap, []byte("- a\n- b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpdateFileSettings(notMap, zero); err == nil {
		t.Error("UpdateFileSettings(root list) = nil error")
	}

	// Секция не маппинг.
	badSection := filepath.Join(tmp, "section.yaml")
	if err := os.WriteFile(badSection, []byte("tray: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UpdateFileSettings(badSection, zero); err == nil || !strings.Contains(err.Error(), "tray") {
		t.Errorf("UpdateFileSettings(tray scalar) = %v, want tray error", err)
	}
}

func TestDSNEscapesCredentials(t *testing.T) {
	db := Default().Database
	db.User = "print stat"
	db.Password = "p@ss w/ord?#"
	db.DBName = "printstat"

	u, err := url.Parse(db.DSN())
	if err != nil {
		t.Fatalf("url.Parse(DSN) error = %v", err)
	}
	if u.Scheme != "postgres" || u.Host != "127.0.0.1:5432" || u.Path != "/printstat" {
		t.Errorf("unexpected DSN parts: scheme=%q host=%q path=%q", u.Scheme, u.Host, u.Path)
	}
	pw, _ := u.User.Password()
	if u.User.Username() != "print stat" || pw != "p@ss w/ord?#" {
		t.Errorf("credentials were not preserved: user=%q password=%q", u.User.Username(), pw)
	}
	q := u.Query()
	if q.Get("sslmode") != "disable" || q.Get("connect_timeout") != "5" {
		t.Errorf("unexpected query: %v", q)
	}
}
