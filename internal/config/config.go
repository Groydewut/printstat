// Package config загружает и валидирует YAML-конфигурацию PrintStat.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // IANA-зоны (например, Europe/Moscow) внутри бинарника на Windows

	"gopkg.in/yaml.v3"
)

// Config — корневая конфигурация приложения.
type Config struct {
	App           AppConfig           `yaml:"app"`
	Database      DatabaseConfig      `yaml:"database"`
	Collector     CollectorConfig     `yaml:"collector"`
	Resilience    ResilienceConfig    `yaml:"resilience"`
	Notifications NotificationsConfig `yaml:"notifications"`
	Tray          TrayConfig          `yaml:"tray"`
	UI            UIConfig            `yaml:"ui"`
	Logging       LoggingConfig       `yaml:"logging"`
}

type AppConfig struct {
	Name           string `yaml:"name"`
	DataDir        string `yaml:"data_dir"`
	Timezone       string `yaml:"timezone"`
	SingleInstance bool   `yaml:"single_instance"`
}

// DatabaseDriverSQLite — встроенная локальная БД по умолчанию (файл SQLite).
// DatabaseDriverPostgres — опциональный внешний PostgreSQL.
const (
	DatabaseDriverSQLite   = "sqlite"
	DatabaseDriverPostgres = "postgres"
)

type DatabaseConfig struct {
	Driver            string        `yaml:"driver"` // sqlite (по умолчанию) | postgres
	Path              string        `yaml:"path"`   // файл SQLite относительно app.data_dir
	Host              string        `yaml:"host"`
	Port              int           `yaml:"port"`
	User              string        `yaml:"user"`
	Password          string        `yaml:"password"`
	DBName            string        `yaml:"dbname"`
	SSLMode           string        `yaml:"sslmode"`
	ConnectTimeout    time.Duration `yaml:"connect_timeout"`
	MaxConns          int           `yaml:"max_conns"`
	MinConns          int           `yaml:"min_conns"`
	MaxConnLifetime   time.Duration `yaml:"max_conn_lifetime"`
	MaxConnIdleTime   time.Duration `yaml:"max_conn_idle_time"`
	HealthCheckPeriod time.Duration `yaml:"health_check_period"`
	AutoMigrate       bool          `yaml:"auto_migrate"`
}

// DriverName возвращает нормализованное имя драйвера БД.
// Пустое значение означает SQLite (значение по умолчанию).
func (d DatabaseConfig) DriverName() string {
	s := strings.ToLower(strings.TrimSpace(d.Driver))
	if s == "" {
		return DatabaseDriverSQLite
	}
	return s
}

type CollectorConfig struct {
	AutoStart            bool            `yaml:"auto_start"`
	PrintersPollInterval time.Duration   `yaml:"printers_poll_interval"`
	SpoolerPollInterval  time.Duration   `yaml:"spooler_poll_interval"`
	StatusStaleAfter     time.Duration   `yaml:"status_stale_after"`
	EventLog             EventLogConfig  `yaml:"event_log"`
	PrintJobs            PrintJobsConfig `yaml:"print_jobs"`
	SNMP                 SNMPConfig      `yaml:"snmp"`
}

type EventLogConfig struct {
	Channel          string        `yaml:"channel"`
	AutoEnable       bool          `yaml:"auto_enable"`
	CompletedEventID int           `yaml:"completed_event_id"`
	ErrorEventID     int           `yaml:"error_event_id"`
	StartFrom        string        `yaml:"start_from"`
	BookmarkFile     string        `yaml:"bookmark_file"`
	ReconnectDelay   time.Duration `yaml:"reconnect_delay"`
}

type PrintJobsConfig struct {
	Enabled      bool          `yaml:"enabled"`
	PollInterval time.Duration `yaml:"poll_interval"`
}

type SNMPConfig struct {
	Enabled      bool          `yaml:"enabled"`
	Community    string        `yaml:"community"`
	Version      string        `yaml:"version"`
	Port         int           `yaml:"port"`
	Timeout      time.Duration `yaml:"timeout"`
	Retries      int           `yaml:"retries"`
	PollInterval time.Duration `yaml:"poll_interval"`
}

type ResilienceConfig struct {
	BufferSize       int           `yaml:"buffer_size"`
	SpillFile        string        `yaml:"spill_file"`
	SpillMaxBytes    int64         `yaml:"spill_max_bytes"`
	FlushInterval    time.Duration `yaml:"flush_interval"`
	FlushBatchSize   int           `yaml:"flush_batch_size"`
	RetryMinInterval time.Duration `yaml:"retry_min_interval"`
	RetryMaxInterval time.Duration `yaml:"retry_max_interval"`
}

type NotificationsConfig struct {
	Enabled           bool          `yaml:"enabled"`
	AppID             string        `yaml:"app_id"`
	MinInterval       time.Duration `yaml:"min_interval"`
	LowTonerThreshold int           `yaml:"low_toner_threshold"`
	NotifyOn          []string      `yaml:"notify_on"`
}

type TrayConfig struct {
	Enabled        bool   `yaml:"enabled"`
	StartMinimized bool   `yaml:"start_minimized"`
	CloseToTray    bool   `yaml:"close_to_tray"`
	Autostart      bool   `yaml:"autostart"`
	Tooltip        string `yaml:"tooltip"`
}

type UIConfig struct {
	Title         string `yaml:"title"`
	Width         int    `yaml:"width"`
	Height        int    `yaml:"height"`
	MinWidth      int    `yaml:"min_width"`
	MinHeight     int    `yaml:"min_height"`
	DashboardDays int    `yaml:"dashboard_days"`
	TopLimit      int    `yaml:"top_limit"`
	JobsPageSize  int    `yaml:"jobs_page_size"`
}

type LoggingConfig struct {
	Level      string `yaml:"level"`
	Console    bool   `yaml:"console"`
	File       string `yaml:"file"`
	MaxSizeMB  int    `yaml:"max_size_mb"`
	MaxBackups int    `yaml:"max_backups"`
	MaxAgeDays int    `yaml:"max_age_days"`
	Compress   bool   `yaml:"compress"`
}

// Default возвращает конфигурацию со значениями по умолчанию.
// Они совпадают с config.yaml в репозитории.
func Default() *Config {
	return &Config{
		App: AppConfig{
			Name:           "PrintStat",
			DataDir:        "",
			Timezone:       "Local",
			SingleInstance: true,
		},
		Database: DatabaseConfig{
			Driver:            DatabaseDriverSQLite,
			Path:              "printstat.db",
			Host:              "127.0.0.1",
			Port:              5432,
			User:              "printstat",
			Password:          "",
			DBName:            "printstat",
			SSLMode:           "disable",
			ConnectTimeout:    5 * time.Second,
			MaxConns:          10,
			MinConns:          1,
			MaxConnLifetime:   30 * time.Minute,
			MaxConnIdleTime:   10 * time.Minute,
			HealthCheckPeriod: 30 * time.Second,
			AutoMigrate:       true,
		},
		Collector: CollectorConfig{
			AutoStart:            true,
			PrintersPollInterval: 10 * time.Second,
			SpoolerPollInterval:  15 * time.Second,
			StatusStaleAfter:     60 * time.Second,
			EventLog: EventLogConfig{
				Channel:          "Microsoft-Windows-PrintService/Operational",
				AutoEnable:       true,
				CompletedEventID: 307,
				ErrorEventID:     372,
				StartFrom:        "now",
				BookmarkFile:     "state/eventlog.bookmark",
				ReconnectDelay:   2 * time.Second,
			},
			PrintJobs: PrintJobsConfig{
				Enabled:      true,
				PollInterval: 2 * time.Second,
			},
			SNMP: SNMPConfig{
				Enabled:      false,
				Community:    "public",
				Version:      "2c",
				Port:         161,
				Timeout:      2 * time.Second,
				Retries:      1,
				PollInterval: 5 * time.Minute,
			},
		},
		Resilience: ResilienceConfig{
			BufferSize:       10000,
			SpillFile:        "state/pending_events.jsonl",
			SpillMaxBytes:    50 << 20,
			FlushInterval:    2 * time.Second,
			FlushBatchSize:   200,
			RetryMinInterval: 2 * time.Second,
			RetryMaxInterval: 60 * time.Second,
		},
		Notifications: NotificationsConfig{
			Enabled:           true,
			AppID:             "PrintStat",
			MinInterval:       10 * time.Second,
			LowTonerThreshold: 10,
			NotifyOn:          []string{"Offline", "PaperJam", "Error", "LowToner"},
		},
		Tray: TrayConfig{
			Enabled:        true,
			StartMinimized: false,
			CloseToTray:    true,
			Autostart:      false,
			Tooltip:        "PrintStat — мониторинг печати",
		},
		UI: UIConfig{
			Title:         "PrintStat — статистика печати",
			Width:         1360,
			Height:        860,
			MinWidth:      1100,
			MinHeight:     720,
			DashboardDays: 30,
			TopLimit:      10,
			JobsPageSize:  50,
		},
		Logging: LoggingConfig{
			Level:      "info",
			Console:    true,
			File:       "logs/printstat.log",
			MaxSizeMB:  20,
			MaxBackups: 5,
			MaxAgeDays: 30,
			Compress:   true,
		},
	}
}

// Load читает YAML, применяет значения по умолчанию, env-override пароля БД,
// разрешает относительные пути от data_dir и валидирует конфигурацию.
func Load(path string) (*Config, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("config: absolute path %q: %w", path, err)
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return nil, fmt.Errorf("config: read %q: %w", absPath, err)
	}

	cfg := Default()
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("config: parse %q: %w", absPath, err)
	}

	// Секрет БД не храним в репозитории/конфиге в проде.
	if pw, ok := os.LookupEnv("PRINTSTAT_DB_PASSWORD"); ok {
		cfg.Database.Password = pw
	}
	cfg.Database.Driver = cfg.Database.DriverName()

	if err := cfg.resolvePaths(filepath.Dir(absPath)); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// resolvePaths превращает app.data_dir в абсолютный путь, а относительные
// пути файлов состояния/логов — в пути относительно data_dir.
func (c *Config) resolvePaths(configDir string) error {
	dataDir := strings.TrimSpace(os.ExpandEnv(c.App.DataDir))
	if dataDir == "" {
		dataDir = defaultDataDir(configDir)
	} else {
		dataDir = expandHome(dataDir)
		if !filepath.IsAbs(dataDir) {
			dataDir = filepath.Join(configDir, dataDir)
		}
	}
	absDataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return fmt.Errorf("config: resolve app.data_dir: %w", err)
	}
	c.App.DataDir = filepath.Clean(absDataDir)

	resolve := func(p string) string {
		p = strings.TrimSpace(os.ExpandEnv(p))
		if p == "" {
			return ""
		}
		p = expandHome(p)
		if !filepath.IsAbs(p) {
			p = filepath.Join(c.App.DataDir, p)
		}
		return filepath.Clean(p)
	}

	if c.Database.DriverName() == DatabaseDriverSQLite {
		c.Database.Path = resolve(c.Database.Path)
	}
	c.Logging.File = resolve(c.Logging.File)
	c.Collector.EventLog.BookmarkFile = resolve(c.Collector.EventLog.BookmarkFile)
	c.Resilience.SpillFile = resolve(c.Resilience.SpillFile)
	return nil
}

// defaultDataDir выбирает пользовательский каталог данных:
//   - Windows: %LOCALAPPDATA%\PrintStat;
//   - Linux/macOS: $XDG_DATA_HOME/printstat или ~/.local/share/printstat.
func defaultDataDir(configDir string) string {
	if runtime.GOOS == "windows" {
		if v := os.Getenv("LOCALAPPDATA"); v != "" {
			return filepath.Join(v, "PrintStat")
		}
		if v, err := os.UserConfigDir(); err == nil {
			return filepath.Join(v, "PrintStat")
		}
	}
	if v := os.Getenv("XDG_DATA_HOME"); v != "" {
		return filepath.Join(v, "printstat")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".local", "share", "printstat")
	}
	return filepath.Join(configDir, "printstat-data")
}

func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`) {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	if p == "~" {
		return home
	}
	return filepath.Join(home, p[2:])
}

// DefaultConfigPath возвращает пользовательский путь к config.yaml:
//   - Windows: %LOCALAPPDATA%\PrintStat\config.yaml;
//   - Linux/macOS: $XDG_DATA_HOME/printstat/config.yaml
//     (или ~/.local/share/printstat/config.yaml).
func DefaultConfigPath() (string, error) {
	dir := defaultDataDir("")
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("config: cannot determine user data directory")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("config: resolve user data dir %q: %w", dir, err)
	}
	return filepath.Join(abs, "config.yaml"), nil
}

// EnsureDefaultConfig создаёт файл конфигурации по path из встроенного
// defaultYAML, если файла ещё нет. Уже существующий файл не изменяется.
// Возвращает true, если файл был создан.
func EnsureDefaultConfig(path string, defaultYAML []byte) (bool, error) {
	if len(bytes.TrimSpace(defaultYAML)) == 0 {
		return false, errors.New("config: default YAML is empty")
	}
	if strings.TrimSpace(path) == "" {
		return false, errors.New("config: config path is empty")
	}
	if st, err := os.Stat(path); err == nil {
		if st.IsDir() {
			return false, fmt.Errorf("config: %q is a directory", path)
		}
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("config: stat %q: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, fmt.Errorf("config: create directory for %q: %w", path, err)
	}
	if err := writeFileAtomic(path, defaultYAML, 0o644); err != nil {
		return false, fmt.Errorf("config: write default %q: %w", path, err)
	}
	return true, nil
}

// UserSettings — параметры, которые можно менять из интерфейса.
// Сохраняются в config.yaml, не затрагивая остальные параметры и комментарии.
type UserSettings struct {
	Autostart            bool
	TrayEnabled          bool
	StartMinimized       bool
	CloseToTray          bool
	NotificationsEnabled bool
	CollectorAutoStart   bool
}

// UserSettingsFromConfig извлекает текущие изменяемые из UI настройки.
func UserSettingsFromConfig(c *Config) UserSettings {
	if c == nil {
		return UserSettings{}
	}
	return UserSettings{
		Autostart:            c.Tray.Autostart,
		TrayEnabled:          c.Tray.Enabled,
		StartMinimized:       c.Tray.StartMinimized,
		CloseToTray:          c.Tray.CloseToTray,
		NotificationsEnabled: c.Notifications.Enabled,
		CollectorAutoStart:   c.Collector.AutoStart,
	}
}

// UpdateFileSettings обновляет в config.yaml только переданные пользовательские
// настройки, сохраняя остальные поля, порядок и комментарии. Запись атомарная;
// итоговый YAML проверяется строгим декодером и Validate.
func UpdateFileSettings(path string, s UserSettings) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("config: config path is empty")
	}
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("config: stat %q: %w", path, err)
	}
	if st.IsDir() {
		return fmt.Errorf("config: %q is a directory", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("config: read %q: %w", path, err)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("config: parse %q: %w", path, err)
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("config: %q: root must be a mapping", path)
	}
	root := doc.Content[0]
	updates := []struct {
		path  []string
		value bool
	}{
		{[]string{"tray", "autostart"}, s.Autostart},
		{[]string{"tray", "enabled"}, s.TrayEnabled},
		{[]string{"tray", "start_minimized"}, s.StartMinimized},
		{[]string{"tray", "close_to_tray"}, s.CloseToTray},
		{[]string{"notifications", "enabled"}, s.NotificationsEnabled},
		{[]string{"collector", "auto_start"}, s.CollectorAutoStart},
	}
	for _, u := range updates {
		if err := setMappingBool(root, u.path, u.value); err != nil {
			return fmt.Errorf("config: %s: %w", strings.Join(u.path, "."), err)
		}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return fmt.Errorf("config: encode %q: %w", path, err)
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("config: encode %q: %w", path, err)
	}
	if err := validateConfigBytes(buf.Bytes()); err != nil {
		return fmt.Errorf("config: updated %q is invalid: %w", path, err)
	}
	if err := writeFileAtomic(path, buf.Bytes(), st.Mode().Perm()); err != nil {
		return fmt.Errorf("config: write %q: %w", path, err)
	}
	return nil
}

func validateConfigBytes(data []byte) error {
	cfg := Default()
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	cfg.Database.Driver = cfg.Database.DriverName()
	return cfg.Validate()
}

// setMappingBool устанавливает булево значение по пути ключей в YAML-маппинге,
// создавая недостающие секции. Комментарии существующих узлов сохраняются.
func setMappingBool(m *yaml.Node, path []string, value bool) error {
	if m.Kind != yaml.MappingNode {
		return errors.New("parent node is not a mapping")
	}
	key := path[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value != key {
			continue
		}
		val := m.Content[i+1]
		if len(path) == 1 {
			val.Kind = yaml.ScalarNode
			val.Tag = "!!bool"
			val.Value = strconv.FormatBool(value)
			val.Style = 0
			val.Alias = nil
			val.Content = nil
			return nil
		}
		if val.Kind == yaml.ScalarNode && (val.Tag == "!!null" || val.Value == "") {
			// Пустая секция вида "tray:" — превращаем в маппинг.
			val.Kind = yaml.MappingNode
			val.Tag = "!!map"
			val.Value = ""
			val.Style = 0
		}
		if val.Kind != yaml.MappingNode {
			return fmt.Errorf("section %q is not a mapping", key)
		}
		return setMappingBool(val, path[1:], value)
	}

	keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
	var valNode *yaml.Node
	if len(path) == 1 {
		valNode = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(value)}
	} else {
		valNode = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		if err := setMappingBool(valNode, path[1:], value); err != nil {
			return err
		}
	}
	m.Content = append(m.Content, keyNode, valNode)
	return nil
}

// writeFileAtomic пишет файл через временный файл в том же каталоге и rename,
// чтобы при сбое не оставить частично записанный конфиг.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// EnsureDirs создаёт каталоги данных, логов и состояния.
func (c *Config) EnsureDirs() error {
	dirs := []string{c.App.DataDir}
	if c.Database.DriverName() == DatabaseDriverSQLite && c.Database.Path != "" {
		dirs = append(dirs, filepath.Dir(c.Database.Path))
	}
	if c.Logging.File != "" {
		dirs = append(dirs, filepath.Dir(c.Logging.File))
	}
	if c.Resilience.SpillFile != "" {
		dirs = append(dirs, filepath.Dir(c.Resilience.SpillFile))
	}
	if c.Collector.EventLog.BookmarkFile != "" {
		dirs = append(dirs, filepath.Dir(c.Collector.EventLog.BookmarkFile))
	}
	for _, dir := range dirs {
		if dir == "" || dir == "." {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("config: create directory %q: %w", dir, err)
		}
	}
	return nil
}

// Location возвращает часовой пояс приложения (для расчёта локальных дат).
func (c *Config) Location() (*time.Location, error) {
	return time.LoadLocation(c.App.Timezone)
}

// Validate проверяет конфигурацию и возвращает все найденные ошибки разом.
func (c *Config) Validate() error {
	var errs []error
	add := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}
	positive := func(name string, d time.Duration) {
		if d <= 0 {
			add("%s must be > 0", name)
		}
	}

	if strings.TrimSpace(c.App.Name) == "" {
		add("app.name must not be empty")
	}
	if strings.TrimSpace(c.App.Timezone) == "" {
		add("app.timezone must not be empty")
	} else if _, err := time.LoadLocation(c.App.Timezone); err != nil {
		add("app.timezone: %v", err)
	}

	// Database
	driver := c.Database.DriverName()
	switch driver {
	case DatabaseDriverSQLite:
		if strings.TrimSpace(c.Database.Path) == "" {
			add("database.path must not be empty for sqlite")
		}
	case DatabaseDriverPostgres:
		if strings.TrimSpace(c.Database.Host) == "" {
			add("database.host must not be empty")
		}
		if c.Database.Port < 1 || c.Database.Port > 65535 {
			add("database.port must be in 1..65535")
		}
		if strings.TrimSpace(c.Database.User) == "" {
			add("database.user must not be empty")
		}
		if strings.TrimSpace(c.Database.DBName) == "" {
			add("database.dbname must not be empty")
		}
		switch c.Database.SSLMode {
		case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
		default:
			add("database.sslmode %q is not supported", c.Database.SSLMode)
		}
	default:
		add("database.driver %q is not supported (expected sqlite or postgres)", c.Database.Driver)
	}
	positive("database.connect_timeout", c.Database.ConnectTimeout)
	if c.Database.MaxConns < 1 {
		add("database.max_conns must be >= 1")
	}
	if c.Database.MinConns < 0 {
		add("database.min_conns must be >= 0")
	}
	if c.Database.MinConns > c.Database.MaxConns {
		add("database.min_conns must be <= database.max_conns")
	}
	positive("database.max_conn_lifetime", c.Database.MaxConnLifetime)
	positive("database.max_conn_idle_time", c.Database.MaxConnIdleTime)
	positive("database.health_check_period", c.Database.HealthCheckPeriod)

	// Collector
	positive("collector.printers_poll_interval", c.Collector.PrintersPollInterval)
	positive("collector.spooler_poll_interval", c.Collector.SpoolerPollInterval)
	positive("collector.status_stale_after", c.Collector.StatusStaleAfter)
	if strings.TrimSpace(c.Collector.EventLog.Channel) == "" {
		add("collector.event_log.channel must not be empty")
	}
	if c.Collector.EventLog.CompletedEventID <= 0 {
		add("collector.event_log.completed_event_id must be > 0")
	}
	if c.Collector.EventLog.ErrorEventID <= 0 {
		add("collector.event_log.error_event_id must be > 0")
	}
	switch c.Collector.EventLog.StartFrom {
	case "now", "oldest", "bookmark":
	default:
		add("collector.event_log.start_from must be one of: now, oldest, bookmark")
	}
	positive("collector.event_log.reconnect_delay", c.Collector.EventLog.ReconnectDelay)
	positive("collector.print_jobs.poll_interval", c.Collector.PrintJobs.PollInterval)
	if c.Collector.SNMP.Enabled {
		if strings.TrimSpace(c.Collector.SNMP.Community) == "" {
			add("collector.snmp.community must not be empty")
		}
		switch c.Collector.SNMP.Version {
		case "1", "2c":
		default:
			add("collector.snmp.version must be 1 or 2c")
		}
		if c.Collector.SNMP.Port < 1 || c.Collector.SNMP.Port > 65535 {
			add("collector.snmp.port must be in 1..65535")
		}
		positive("collector.snmp.timeout", c.Collector.SNMP.Timeout)
		if c.Collector.SNMP.Retries < 0 {
			add("collector.snmp.retries must be >= 0")
		}
		positive("collector.snmp.poll_interval", c.Collector.SNMP.PollInterval)
	}

	// Resilience
	if c.Resilience.BufferSize < 1 {
		add("resilience.buffer_size must be >= 1")
	}
	if c.Resilience.SpillMaxBytes < 1 {
		add("resilience.spill_max_bytes must be >= 1")
	}
	positive("resilience.flush_interval", c.Resilience.FlushInterval)
	if c.Resilience.FlushBatchSize < 1 {
		add("resilience.flush_batch_size must be >= 1")
	}
	positive("resilience.retry_min_interval", c.Resilience.RetryMinInterval)
	positive("resilience.retry_max_interval", c.Resilience.RetryMaxInterval)
	if c.Resilience.RetryMaxInterval < c.Resilience.RetryMinInterval {
		add("resilience.retry_max_interval must be >= resilience.retry_min_interval")
	}

	// Notifications
	if c.Notifications.Enabled {
		if strings.TrimSpace(c.Notifications.AppID) == "" {
			add("notifications.app_id must not be empty")
		}
		if c.Notifications.MinInterval < 0 {
			add("notifications.min_interval must be >= 0")
		}
		if c.Notifications.LowTonerThreshold < 0 || c.Notifications.LowTonerThreshold > 100 {
			add("notifications.low_toner_threshold must be in 0..100")
		}
	}

	// UI
	if c.UI.Width < 320 {
		add("ui.width must be >= 320")
	}
	if c.UI.Height < 240 {
		add("ui.height must be >= 240")
	}
	if c.UI.MinWidth < 320 {
		add("ui.min_width must be >= 320")
	}
	if c.UI.MinHeight < 240 {
		add("ui.min_height must be >= 240")
	}
	if c.UI.MinWidth > c.UI.Width {
		add("ui.min_width must be <= ui.width")
	}
	if c.UI.MinHeight > c.UI.Height {
		add("ui.min_height must be <= ui.height")
	}
	if c.UI.DashboardDays < 1 || c.UI.DashboardDays > 366 {
		add("ui.dashboard_days must be in 1..366")
	}
	if c.UI.TopLimit < 1 || c.UI.TopLimit > 100 {
		add("ui.top_limit must be in 1..100")
	}
	if c.UI.JobsPageSize < 1 || c.UI.JobsPageSize > 500 {
		add("ui.jobs_page_size must be in 1..500")
	}

	// Logging
	switch c.Logging.Level {
	case "debug", "info", "warn", "error":
	default:
		add("logging.level must be one of: debug, info, warn, error")
	}
	if c.Logging.MaxSizeMB < 0 {
		add("logging.max_size_mb must be >= 0")
	}
	if c.Logging.MaxBackups < 0 {
		add("logging.max_backups must be >= 0")
	}
	if c.Logging.MaxAgeDays < 0 {
		add("logging.max_age_days must be >= 0")
	}

	return errors.Join(errs...)
}

// DSN собирает libpq-совместимую строку подключения.
// Не логировать: содержит пароль.
func (d DatabaseConfig) DSN() string {
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(d.User, d.Password),
		Host:   net.JoinHostPort(d.Host, strconv.Itoa(d.Port)),
		Path:   "/" + d.DBName,
	}
	q := url.Values{}
	q.Set("sslmode", d.SSLMode)
	if d.ConnectTimeout > 0 {
		secs := int(math.Ceil(d.ConnectTimeout.Seconds()))
		if secs < 1 {
			secs = 1
		}
		q.Set("connect_timeout", strconv.Itoa(secs))
	}
	u.RawQuery = q.Encode()
	return u.String()
}
