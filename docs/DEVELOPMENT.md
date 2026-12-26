# PrintStat — заметки разработчика

Документ для тех, кто собирает, тестирует и сопровождает проект. Инструкция для конечного пользователя — в [USER_GUIDE.md](USER_GUIDE.md).

## 1. Стек

- **Go 1.26+** (`go.mod`: `go 1.26.0`), целевая платформа — Windows x64; Linux используется для разработки UI и проверок.
- **Wails v2** (`github.com/wailsapp/wails/v2` v2.17.4, CLI v2.17.0) — окно WebView2 и IPC-биндинги без локального HTTP-сервера.
- **SQLite** `modernc.org/sqlite` (чистый Go, без CGO и системных библиотек).
- **PostgreSQL** `github.com/jackc/pgx/v5` (опционально).
- **Event Log** — `wevtapi.dll` через `golang.org/x/sys/windows`; **WMI/COM** — `go-ole/go-ole` в выделенной Goroutine с `runtime.LockOSThread`; **SNMP** — `gosnmp`.
- **Трей** — `github.com/getlantern/systray`; **уведомления** — `github.com/gen2brain/beeep` (Windows Toast); **логи** — `zerolog` + `lumberjack`; **конфиг** — `yaml.v3`.
- **Фронтенд** — vanilla JS (ES-модули) без сборщика и npm-зависимостей; ECharts 5.6.0 лежит в `frontend/vendor/`; статика собирается копированием в `frontend/dist/` скриптом `frontend/scripts/build.mjs`.

## 2. Архитектура

```text
Windows Event Log ─┐
WMI (Win32_Printer, Win32_PrintJob, счётчики спулера) ─┼─▶ collector ─▶ service ─▶ repository ─▶ SQLite/PostgreSQL
SNMP (тонер) ──────┘                         │
                                             ├─▶ Events.Emit (Wails) ─▶ frontend
                                             └─▶ notifications (Toast)

frontend ── Wails bindings ──▶ app.Bindings ──▶ service / app
```

Пакеты:

- `internal/domain` — модели и статусы, без внешних зависимостей.
- `internal/collector` — источники данных и нормализация в `Job`, `PrinterState`, `SpoolerUpdate`, `TonerReading`; вызывает `Sink` (реализация — `service`).
- `internal/service` — потокобезопасное состояние, буфер и spill-файл, дедупликация, запись в `repository.Store`, уведомления, `Emitter` для push-событий.
- `internal/repository` — интерфейс `Store` и две реализации: `SQLite` и `Postgres`; встроенные миграции; аналитические запросы.
- `internal/config` — дефолты, строгий разбор YAML (`KnownFields(true)`), разрешение путей, валидация, точечное сохранение пользовательских настроек, пользовательский путь конфига.
- `internal/app` — `App` (жизненный цикл, мониторинг, трей, автозапуск, настройки, папки, CSV, события) и `Bindings` (тонкий фасад для JS).
- `internal/logging`, `internal/notifications` — логирование и Toast.
- `main.go` — разбор `-config`/`-version`, автосоздание конфига из встроенного `config.yaml`, инициализация БД/сервиса/коллектора/Wails, выбор поведения окна и трея.

### Поток данных и гарантии

- **Первый запуск.** `config.yaml` встроен через `//go:embed config.yaml`. Если файл не найден в стандартных местах, он создаётся атомарно в `%LOCALAPPDATA%\PrintStat\config.yaml` (Unix: `$XDG_DATA_HOME/printstat/config.yaml`). Явно заданный `-config`/`PRINTSTAT_CONFIG` требует существующего файла.
- **Порядок старта сервиса.** `Service.Start` сначала выполняет best-effort `EnsureReady` (ping + миграции, таймаут 2 с), затем загружает принтеров из БД и запускает циклы записи/уведомлений. Недоступная БД не блокирует запуск окна.
- **Надёжность записи.** События попадают в кольцевой буфер в памяти (`resilience.buffer_size`). При переполнении или остановке они переливаются в `spill_file` (JSONL, лимит `spill_max_bytes`, при переполнении отбрасываются самые старые записи). Фоновый цикл дозаписи повторяет попытки с экспоненциальной задержкой. Дедупликация заданий — по `job_uid`, событий принтеров — по `event_uid`.
- **Агрегаты.** `daily_stats` обновляются в той же транзакции, что и вставка задания, чтобы повторная обработка не удваивала счётчики.
- **Wails.** Биндинги не принимают `context.Context`; `App` хранит контекст из `OnStartup` и создаёт таймауты: 15 с на запросы UI, 2 мин на экспорт. `App` защищает конфиг/состояние мьютексами.
- **Push-события** (`internal/app/dto.go`): `job:completed`, `printer:status_changed`, `status:changed`. Фронтенд объединяет всплески в отложенное обновление (`scheduleRefresh`). `StatusDTO` дополнительно содержит поля `event_log_channel`, `event_log_enabled`, `event_log_known`, `event_log_auto_enable`, `event_log_subscribed`, `event_log_error`; `GetStatus` заполняет их через type assertion к `collector.EventLogStatus()`, а `Bindings.EnableEventLog` вызывает `App.EnableEventLog` (таймаут 2 мин, после завершения — `emitStatus`).
- **Настройки.** `config.UpdateFileSettings` меняет только шесть булевых ключей (`tray.autostart`, `tray.enabled`, `tray.start_minimized`, `tray.close_to_tray`, `notifications.enabled`, `collector.auto_start`), сохраняя комментарии и остальные поля. Запись атомарная (tmp + fsync + rename) с проверкой итогового YAML. `SaveSettings` обновляет `a.cfg`, применяет автозапуск и уведомления сразу; параметры трея и `collector.auto_start` помечаются `restart_required`.

## 3. Окружение

- Go 1.26+ (проверено на 1.27.x).
- Node.js 24+ (проверено на 26.x) — только для сборки/тестов фронтенда, npm-зависимостей нет.
- Wails CLI v2.17.0:
  ```bash
  go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.0
  # PATH должен включать $(go env GOPATH)/bin
  ```
- Windows: для сборки достаточно Go + Node + Wails CLI (CGO не нужен).
- Linux (разработка/тесты): GTK3 и WebKitGTK 4.1, например в Debian/Ubuntu:
  ```bash
  sudo apt-get install -y libgtk-3-dev libwebkit2gtk-4.1-dev
  ```
  Для сборки используется тег `webkit2_41`.
- PostgreSQL 14+ — только для интеграционных тестов и опционального драйвера.

## 4. Сборка и запуск

```bash
# 1. Фронтенд (создаёт frontend/dist, который встраивается в бинарник)
cd frontend
npm run build
cd ..

# 2. Windows-сборка из Windows или кросс-сборкой из Linux
wails build -platform windows/amd64 -nosyncgomod -ldflags "-X main.version=0.1.1"
# → build/bin/PrintStat.exe
```

- `-skipbindings` ускоряет сборку, если биндинги не менялись; **без него Wails перегенерирует `frontend/wailsjs/`**.
- `-trimpath` убирает локальные пути из бинарника (используется в CI/релизе).
- Пример Linux-сборки для разработки:
  ```bash
  wails build -platform linux/amd64 -nopackage -nosyncgomod -skipbindings -tags webkit2_41
  ```
- `wails dev -tags webkit2_41` — режим разработки с hot reload (на Linux; на Windows тег не нужен).
- Версия подставляется в `main.version` через `-ldflags "-X main.version=..."`; `PrintStat.exe -version` печатает её и завершается.

> При запуске из корня репозитория приложение найдёт корневой `config.yaml` (он же — шаблон по умолчанию) и может записать в него настройки из UI. Для экспериментов запускайте из другого рабочего каталога или передавайте `-config <копия>`.

### Генерация Wails-биндингов

При изменении экспортируемых методов `app.Bindings` или DTO (JSON-теги видны JS) выполните `wails build -platform windows/amd64 -nosyncgomod` без `-skipbindings` (или `wails dev`) и закоммитьте обновлённые `frontend/wailsjs/go/app/Bindings.js`, `Bindings.d.ts`, `models.ts`.

## 5. Фронтенд

- Исходники: `frontend/index.html`, `frontend/src/{main.js,api.js,charts.js,util.js,i18n.js,styles.css}`.
- `api.js` — обёртка над `window.go.app.Bindings.*` и `window.runtime.EventsOn`.
- `i18n.js` — словари RU/EN, `t(key, params)`, `getLang`/`setLang`/`toggleLang`, применение к статической разметке по атрибутам `data-i18n`, `data-i18n-title`, `data-i18n-aria-label`, `data-i18n-placeholder`; выбор языка хранится в `localStorage` под ключом `printstat.lang` (по умолчанию `ru`). При переключении обновляются все динамические блоки и графики (`charts.relocalize()`), атрибут `lang` у `<html>` и заголовок окна.
- `util.js` — чистые функции (форматирование с учётом локали, даты, сборка DTO, подписи статусов) — покрыты Node-тестами. Новые строки интерфейса добавляйте ключом в оба словаря `i18n.js` и разметкой/вызовом `t()`, а не литералом.
- `scripts/build.mjs` копирует `index.html`, `src/`, `vendor/` в `frontend/dist/`. **`frontend/dist/` коммитится**, потому что от него зависит `//go:embed all:frontend/dist` при обычном `go test ./...` / `go build ./...`, а также для проверки актуальности в CI (`git diff --exit-code -- frontend/dist`).
- Никаких внешних CDN, шрифтов и сетевых запросов. ECharts и `ECHARTS-LICENSE.txt` лежат локально.
- Тесты: `cd frontend && npm test` (Node test runner, 14 тестов: util, api, i18n).
- После изменения `src/` обязательно выполните `npm run build` и закоммитьте `frontend/dist`.

## 6. Тесты и проверки

```bash
gofmt -l .                      # пусто (кроме игнорируемых каталогов)
go vet ./...
go test ./... -race -count=1
```

Linux с WebKitGTK 4.1: добавляйте тег `-tags webkit2_41` к `go vet`/`go test` (в CI так и делается). Проверка Windows-компиляции без Windows-раннера:

```bash
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...
```

Фронтенд:

```bash
cd frontend && npm test && npm run build
```

PostgreSQL-интеграция (`internal/repository/postgres_integration_test.go`) запускается только при заданном `PRINTSTAT_TEST_DSN`. **Внимание: тесты очищают таблицы в указанной БД** — используйте отдельную тестовую базу:

```bash
PRINTSTAT_TEST_DSN='postgres://user@127.0.0.1:5432/printstat_test?sslmode=disable' \
  go test ./internal/repository -race -count=1
```

Покрытие: парсинг/обогащение событий Event Log (включая старт 800/801, длительность, fallback пользователя), состояние и автовключение Event Log (менеджер статуса, разбор `EVT_VARIANT`, DTO/биндинг `EnableEventLog`), состояние принтеров и спулера, буфер/spill/дедупликация, уведомления и антиспам, миграции и SQLite-интеграция `service → repository`, настройки и их сохранение, CSV, биндинги/DTO, жизненный цикл и трей-хелперы, чистые функции фронтенда и локализация RU/EN. Wails runtime, WMI, Event Log API (`wevtapi`/UAC), реестр и Toast в unit-тестах не запускаются — они проверяются только на живой Windows (см. чек-лист приёмки у сопровождающего).

CI (`.github/workflows/ci.yml`):

- `frontend` — Node-тесты, сборка и проверка актуальности `frontend/dist`.
- `linux` — `go vet` и `go test -race -tags webkit2_41 ./...`.
- `windows` — `go vet`, `go test`, сборка `PrintStat.exe` через Wails CLI, проверка `-version`, выгрузка артефакта.

## 7. Конфигурация

- `config.Default()` и `config.yaml` должны совпадать; тест `TestEmbeddedDefaultConfigMatchesDefaults` (корневой пакет) сверяет встроенный `config.yaml` с дефолтами.
- Загрузка строгая (`KnownFields(true)`): новое поле в YAML требует поля в структуре `internal/config`.
- `app.data_dir: ""` → `%LOCALAPPDATA%\PrintStat` (Unix: `$XDG_DATA_HOME/printstat` или `~/.local/share/printstat`). Относительный `app.data_dir` разрешается от каталога конфига. Остальные относительные пути разрешаются от `app.data_dir`.
- `database.driver` пустой трактуется как `sqlite`. `PRINTSTAT_DB_PASSWORD` переопределяет `database.password` и не записывается в файл.
- `collector.event_log.start_from`: `now` | `oldest` | `bookmark`. Закладка (`state/eventlog.bookmark`) хранит последний обработанный `RecordID`.
- `collector.event_log.auto_enable`: при `true` `eventLogManager` при старте один раз (за процесс) запрашивает UAC для включения отключённого канала; при `false` — только проверка и ручное включение. Статус канала отдаётся в `StatusDTO` (`event_log_*`) и используется UI для баннера/кнопки «Включить журнал»; биндинг `EnableEventLog` повторяет запрос.
- `collector.print_jobs.enabled`: WMI-опрос `Win32_PrintJob` (`Name, JobId, Color, Owner`) пополняет кэш `enrichCache`: цвет задания и `Owner` как fallback имени пользователя.
- Время печати: события 800 (`Spooling job`) / 801 (`Printing job`) записывают время старта по JobId в `enrichCache`; событие 307 вычисляет `duration_ms = TimeCreated(307) − start`. Без старта `duration_ms` остаётся `NULL` (в UI «—»).
- Пользователь задания: `Param3` события 307 (или `Param2` у 372); при пустом/служебном значении — `Win32_PrintJob.Owner` из кэша, затем текущий пользователь Windows (`os/user.Current`).
- Чтобы добавить настройку в окно «Настройки», нужно согласованно обновить: `config.UserSettings`/`UserSettingsFromConfig` и список в `UpdateFileSettings`; `SettingsDTO`/`SettingsUpdateDTO`; `App.GetSettings`/`SaveSettings`; `frontend` (`readSettingsForm`, `applySettings`, `buildSettingsUpdate`, разметка и стили); тесты Go и Node.

## 8. Хранилище и миграции

- Фабрика `repository.OpenStore(ctx, cfg.Database)` выбирает SQLite или PostgreSQL по `DriverName()`.
- **SQLite:** `internal/repository/sqlite.go`; DSN с WAL, `foreign_keys`, `busy_timeout`, `_txlock=immediate`; пул из одного соединения; `EnsureReady` открывает БД и применяет миграции. Миграции — `migrations/sqlite/<version>_<name>.sql` (без `BEGIN/COMMIT`: раннер сам оборачивает в транзакцию).
- **PostgreSQL:** `internal/repository/postgres.go`; пул `pgxpool`, миграции — `migrations/<version>_<name>.sql`; раннер и таблица `schema_migrations` в `migrate.go`.
- Обе директории миграций встроены через `migrations/embed.go` (`//go:embed *.sql sqlite/*.sql`). Новую миграцию добавляйте с новым номером версии; при изменении логики, общей для обоих драйверов, обычно нужны файлы в обеих директориях. Схемы диалектов не идентичны (типы, `GENERATED`, индексы) — проверяйте тестами на обоих движках.
- SQLite-тесты: `internal/repository/sqlite_test.go`, `internal/service/sqlite_integration_test.go`; PostgreSQL — `postgres_integration_test.go`.

## 9. Windows-интеграции

- **Event Log** (`internal/collector/eventlog_windows.go`, `eventlog_manager.go`): pull-подписка `EvtSubscribe` на канал `Microsoft-Windows-PrintService/Operational` (события 307, 372, 800/801, 805), чтение через `EvtNext`/`EvtRender`, переподключение с сохранением закладки. Состояние канала читается через `EvtOpenChannelConfig`/`EvtGetChannelConfigProperty` (`EvtChannelConfigEnabled`; разбор `EVT_VARIANT`: union @0 размером с указатель, затем `ULONG Count`, затем `ULONG Type`, BOOL — в первых 4 байтах union). Если канал отключён, цикл не подписывается и раз в `channelCheckInterval` (3 с) перепроверяет состояние. Включение — `ShellExecuteExW` с verb `runas` для `wevtutil sl <channel> /e:true` (один запрос UAC с `SEE_MASK_NOCLOSEPROCESS`, ожидание процесса с учётом ctx и проверкой кода выхода). Консольное окно не появляется (`SW_HIDE`). `eventLogManager` хранит статус `Known/Enabled/Subscribed/Error/AutoEnable`, сериализует запросы включения и будит цикл подписки через канал; `auto_enable` разрешает один автоматический запрос UAC за запуск, кнопка в UI вызывает `EnableEventLog` через биндинг. Если включить не удалось/запрос отменён, в лог пишутся предупреждения, а UI показывает баннер со статусом и кнопкой повтора.
- **WMI** (`internal/collector/wmi_windows.go`): COM только в выделенной горутине с `runtime.LockOSThread()` и `CoInitializeEx`; опрашивает `Win32_Printer`, `Win32_PerfFormattedData_Spooler_PrintQueue`, `Win32_PrintJob` (`Name, JobId, Color, Owner` — цвет для обогащения 307 и владелец как fallback имени пользователя). На не-Windows — заглушка `collector_other.go` (статус Event Log остаётся `Known=false`, `EnableEventLog` возвращает ошибку).
- **SNMP** (`internal/collector/snmp.go`): для сетевых принтеров с IP из WMI; минимальный процент заполнения расходников по `prtMarkerSuppliesMaxCapacity`/`prtMarkerSuppliesLevel` (RFC 3805). По умолчанию выключен.
- **Трей** (`internal/app/tray_windows.go`): `systray.Run` в отдельной горутине с `LockOSThread`; иконка `internal/app/assets/tray.ico` встроена. На не-Windows — no-op заглушка.
- **Автозапуск** (`internal/app/autostart_windows.go`): `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, значение `PrintStat`, команда с экранированными путём к exe и `-config`. На не-Windows — no-op.
- **Открытие папок** (`openpath_windows.go` / `openpath_other.go`): `explorer.exe` на Windows, `xdg-open`/`open` на Unix/macOS.
- **Фатальные ошибки запуска** (`fatal_windows.go`): `MessageBoxW` + stderr; на Unix — только stderr.
- **CSV** (`internal/app/csv.go`): UTF-8 BOM, `;`, CRLF, атомарная запись через временный файл.
- **Сборка Windows** идёт с `CGO_ENABLED=0`; не добавляйте C-зависимости.

## 10. Соглашения

- Сообщения интерфейса — на русском и английском (словари `i18n.js`, выбор пользователя); сообщения ошибок бэкенда и документация — на русском; идентификаторы кода и JSON-ключи — на английском, JSON в `snake_case`.
- Ошибки оборачиваются с контекстом (`fmt.Errorf("...: %w", err)`), в UI возвращаются понятные русские сообщения.
- Новые функции сопровождайте тестами; изменения конфигурации — тестами валидации/сохранения; изменения фронтенда — Node-тестами и пересборкой `frontend/dist`.
- Не коммитьте `build/bin/`, локальные БД/логи, `printstat-plan.md` (внутренний черновик, в `.gitignore`) и файлы с секретами. Пароль PostgreSQL — только через `PRINTSTAT_DB_PASSWORD` или локальный конфиг вне git.

## 11. Релиз

Релиз запускается тегом вида `vX.Y.Z` (или `vX.Y.Z-rc.1`) командой `git push origin v0.1.1`. Workflow `.github/workflows/release.yml` на `windows-latest`:

1. Проверяет формат тега, запускает Node- и Go-тесты.
2. Подставляет версию: `main.version` = версия из тега (полная, включая prerelease-суффикс), `wails.json` → `info.productVersion` и `frontend/package.json` → `version` = числовая часть `X.Y.Z`.
3. Собирает `PrintStat.exe` (`wails build -platform windows/amd64 -nosyncgomod -skipbindings -trimpath -ldflags "-X main.version=..."`).
4. Готовит `PrintStat-<версия>-windows-amd64.zip` (exe, README, LICENSE, `docs/USER_GUIDE.md`, скриншоты), отдельный `PrintStat-<версия>-windows-amd64.exe` и `SHA256SUMS.txt`.
5. Создаёт **черновик** GitHub Release с этими файлами и автоматическими заметками. Черновик нужно проверить и опубликовать вручную.

Для работы `gh release create` в workflow нужны права `contents: write` (заданы в workflow) и разрешение Actions создавать релизы в настройках репозитория. Установщик NSIS (`wails build -nsis`), подпись кода и автообновление пока не настроены — это следующие шаги.

Перед первым релизом проверьте вручную на Windows: включение канала Event Log, сбор заданий и статусов, трей, автозапуск, уведомления, настройки, SQLite/PostgreSQL, портативный режим и установку из ZIP. Примерный список — в локальном чек-листе приёмки у сопровождающего (в репозиторий не входит).
