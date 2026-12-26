package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/rs/zerolog"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/logger"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/windows"

	"printstat/internal/app"
	"printstat/internal/collector"
	"printstat/internal/config"
	"printstat/internal/logging"
	"printstat/internal/notifications"
	"printstat/internal/repository"
	"printstat/internal/service"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/appicon.png
var appIcon []byte

//go:embed config.yaml
var defaultConfigYAML []byte

// version подставляется при сборке: -ldflags "-X main.version=1.2.3".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if bindingsMode() {
		return runBindingsGeneration()
	}
	fs := flag.NewFlagSet("PrintStat", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	configFlag := fs.String("config", "", "путь к config.yaml (по умолчанию: PRINTSTAT_CONFIG, рядом с exe или в рабочем каталоге)")
	showVersion := fs.Bool("version", false, "показать версию и выйти")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Println("PrintStat", version)
		return 0
	}

	cfgPath, createDefault, err := resolveConfigPath(*configFlag)
	if err != nil {
		fatal("PrintStat — ошибка конфигурации", err.Error())
		return 1
	}
	configCreated := false
	if createDefault {
		// Первый запуск без config.yaml: создаём пользовательский конфиг из
		// встроенного шаблона (рядом с exe/в рабочем каталоге файл не обязателен).
		configCreated, err = config.EnsureDefaultConfig(cfgPath, defaultConfigYAML)
		if err != nil {
			fatal("PrintStat — ошибка конфигурации", err.Error())
			return 1
		}
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fatal("PrintStat — ошибка конфигурации", configLoadError(err, *configFlag != "" || os.Getenv("PRINTSTAT_CONFIG") != ""))
		return 1
	}
	if err := cfg.EnsureDirs(); err != nil {
		fatal("PrintStat — ошибка файловой системы", err.Error())
		return 1
	}

	log, logCloser, err := logging.New(cfg.Logging)
	if err != nil {
		fatal("PrintStat — ошибка логирования", err.Error())
		return 1
	}
	defer func() { _ = logCloser.Close() }()

	log.Info().
		Str("version", version).
		Str("config", cfgPath).
		Bool("config_created", configCreated).
		Str("data_dir", cfg.App.DataDir).
		Str("db_driver", cfg.Database.DriverName()).
		Str("timezone", cfg.App.Timezone).
		Msg("PrintStat: запуск")
	if configCreated {
		log.Info().Str("config", cfgPath).Msg("PrintStat: создан конфигурационный файл по умолчанию")
	}

	// OpenStore не требует доступности БД: при недоступном хранилище приложение
	// стартует, а сервис буферизует записи до восстановления связи.
	store, err := repository.OpenStore(context.Background(), cfg.Database)
	if err != nil {
		log.Error().Err(err).Msg("PrintStat: не удалось инициализировать хранилище")
		fatal("PrintStat — ошибка базы данных", err.Error())
		return 1
	}
	defer store.Close()

	application, err := app.New(cfg, log, version, app.WithConfigPath(cfgPath))
	if err != nil {
		log.Error().Err(err).Msg("PrintStat: не удалось создать приложение")
		fatal("PrintStat — ошибка запуска", err.Error())
		return 1
	}

	var svcOpts []service.Option
	svcOpts = append(svcOpts, service.WithEmitter(application))
	notifier, nerr := notifications.New(cfg.Notifications, log)
	if nerr != nil {
		// Конфигурация уже провалидирована; ошибка здесь означала бы рассинхрон,
		// но уведомления не должны мешать запуску сбора статистики.
		log.Warn().Err(nerr).Msg("PrintStat: уведомления отключены из-за ошибки настройки")
	} else {
		// Передаём notifier всегда (даже выключенный): сервис умеет включать и
		// выключать уведомления из настроек без перезапуска.
		svcOpts = append(svcOpts, service.WithNotifier(notifier))
	}

	svc, err := service.New(cfg, store, log, svcOpts...)
	if err != nil {
		log.Error().Err(err).Msg("PrintStat: не удалось создать сервис")
		fatal("PrintStat — ошибка запуска", err.Error())
		return 1
	}
	col, err := collector.New(cfg.Collector, svc, log)
	if err != nil {
		log.Error().Err(err).Msg("PrintStat: не удалось создать сборщик данных")
		fatal("PrintStat — ошибка запуска", err.Error())
		return 1
	}
	if err := application.Attach(svc, col); err != nil {
		log.Error().Err(err).Msg("PrintStat: не удалось подключить сервис к приложению")
		fatal("PrintStat — ошибка запуска", err.Error())
		return 1
	}
	defer application.Shutdown()

	bindings := app.NewBindings(application)

	// Трей и сворачивание в трей работают только на Windows: на других ОС
	// закрытие окна должно завершать приложение.
	trayActive := cfg.Tray.Enabled && runtime.GOOS == "windows"
	wailsOpts := &options.App{
		Title:              cfg.UI.Title,
		Width:              cfg.UI.Width,
		Height:             cfg.UI.Height,
		MinWidth:           cfg.UI.MinWidth,
		MinHeight:          cfg.UI.MinHeight,
		BackgroundColour:   options.NewRGB(244, 246, 251),
		StartHidden:        trayActive && cfg.Tray.StartMinimized,
		HideWindowOnClose:  trayActive && cfg.Tray.CloseToTray,
		AssetServer:        &assetserver.Options{Assets: assets},
		OnStartup:          application.OnStartup,
		OnShutdown:         func(ctx context.Context) { application.OnShutdown(ctx) },
		Bind:               []any{bindings},
		Logger:             app.NewWailsLogger(log),
		LogLevel:           wailsLogLevel(cfg.Logging.Level),
		LogLevelProduction: wailsLogLevel(cfg.Logging.Level),
		Windows: &windows.Options{
			Theme:               windows.SystemDefault,
			WindowClassName:     "PrintStatMainWindow",
			WebviewUserDataPath: webviewDataDir(cfg, log),
		},
		Linux: &linux.Options{
			ProgramName: "printstat",
			Icon:        appIcon,
		},
	}
	if cfg.App.SingleInstance {
		wailsOpts.SingleInstanceLock = &options.SingleInstanceLock{
			UniqueId: "printstat-single-instance",
			OnSecondInstanceLaunch: func(_ options.SecondInstanceData) {
				application.ShowWindow()
			},
		}
	}

	runErr := wails.Run(wailsOpts)
	application.Shutdown()
	if runErr != nil {
		log.Error().Err(runErr).Msg("PrintStat: Wails завершился с ошибкой")
		fatal("PrintStat — критическая ошибка", runErr.Error())
		return 1
	}
	log.Info().Msg("PrintStat: работа завершена")
	return 0
}

// configLoadError дополняет ошибку чтения config.yaml понятной подсказкой,
// если файл задан явно через -config/PRINTSTAT_CONFIG, но не найден.
func configLoadError(err error, explicit bool) string {
	msg := err.Error()
	if explicit && errors.Is(err, os.ErrNotExist) {
		msg += " (файл не найден; уберите -config/PRINTSTAT_CONFIG, чтобы PrintStat создал конфигурацию по умолчанию автоматически)"
	}
	return msg
}

// resolveConfigPath определяет путь к config.yaml:
// флаг -config → env PRINTSTAT_CONFIG → рядом с exe → текущий каталог →
// пользовательский путь (%LOCALAPPDATA%\PrintStat\config.yaml на Windows,
// $XDG_DATA_HOME/printstat/config.yaml на Unix).
//
// Третий результат true означает, что это fallback-путь пользовательской
// конфигурации и файла ещё нет — его нужно создать из встроенного шаблона.
// Для явно заданных флага/переменной окружения файл должен существовать.
func resolveConfigPath(flagValue string) (string, bool, error) {
	if v := strings.TrimSpace(flagValue); v != "" {
		abs, err := filepath.Abs(os.ExpandEnv(v))
		if err != nil {
			return "", false, err
		}
		return abs, false, nil
	}
	if v := strings.TrimSpace(os.Getenv("PRINTSTAT_CONFIG")); v != "" {
		abs, err := filepath.Abs(os.ExpandEnv(v))
		if err != nil {
			return "", false, err
		}
		return abs, false, nil
	}

	var candidates []string
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "config.yaml"))
		if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != exe {
			candidates = append(candidates, filepath.Join(filepath.Dir(resolved), "config.yaml"))
		}
	}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "config.yaml"))
	}
	for _, candidate := range candidates {
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			abs, err := filepath.Abs(candidate)
			if err != nil {
				return "", false, err
			}
			return abs, false, nil
		}
	}
	def, err := config.DefaultConfigPath()
	if err != nil {
		return "", false, err
	}
	return def, true, nil
}

// webviewDataDir возвращает каталог профиля WebView2 (внутри data_dir) или ""
// с откатом на путь по умолчанию, если каталог создать не удалось.
func webviewDataDir(cfg *config.Config, log zerolog.Logger) string {
	dir := filepath.Join(cfg.App.DataDir, "webview2")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Warn().Err(err).Str("dir", dir).Msg("PrintStat: не удалось создать каталог WebView2, используется путь по умолчанию")
		return ""
	}
	return dir
}

func wailsLogLevel(level string) logger.LogLevel {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return logger.DEBUG
	case "warn":
		return logger.WARNING
	case "error":
		return logger.ERROR
	default:
		return logger.INFO
	}
}
