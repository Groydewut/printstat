<div align="center">

<img src="build/appicon.png" width="96" alt="PrintStat" />

# PrintStat

**Мониторинг статистики печати для Windows: кто, что, когда и сколько печатает**

[![CI](https://github.com/Groydewut/printstat/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Groydewut/printstat/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Groydewut/printstat?include_prereleases&sort=semver)](https://github.com/Groydewut/printstat/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
![Windows 10/11 x64](https://img.shields.io/badge/Windows-10%2F11%20x64-0078D6?logo=windows)
[![Go](https://img.shields.io/github/go-mod/go-version/Groydewut/printstat)](go.mod)

</div>

PrintStat — легкое настольное приложение для Windows, которое собирает статистику печати из системных источников, хранит её локально (SQLite по умолчанию) или в PostgreSQL и показывает наглядный дашборд. Работает в системном трее, поддерживает автозапуск, уведомления и экспорт журнала в CSV.

![Дашборд PrintStat](docs/screenshots/dashboard.png)

<details>
<summary>Окно настроек (нажмите, чтобы развернуть)</summary>

![Настройки PrintStat](docs/screenshots/settings.png)

</details>

> На скриншотах — демонстрационные данные.

## Возможности

- **Сбор заданий печати** из журнала `Microsoft-Windows-PrintService/Operational`: завершённые (Event ID 307) и ошибочные (372) задания; цвет и число копий уточняются по Event ID 805 и `Win32_PrintJob`, время печати — по событиям старта 800/801 → 307, имя пользователя при пустом поле — из `Win32_PrintJob.Owner` или текущей учётной записи Windows.
- **Автовключение журнала печати**: если канал PrintService отключён, PrintStat при старте сам запрашивает повышение прав через UAC и включает его; при отказе или ошибке в окне появляется баннер с кнопкой «Включить журнал» для повтора запроса, а статус канала виден в интерфейсе.
- **Два языка интерфейса (RU/EN)**: переключатель в шапке меняет все подписи, графики, форматы дат/чисел, тосты и настройки; выбор сохраняется между запусками.
- **Состояние принтеров и очередей** через WMI (`Win32_Printer`, счётчики спулера, `Win32_PrintJob`).
- **Уровень тонера/чернил** по SNMP (опционально, для сетевых принтеров с известным IP).
- **Дашборд**: 6 KPI-карточек и 6 интерактивных графиков ECharts (динамика по дням, активность по часам, Ч/Б и цвет, топ пользователей, топ принтеров, ошибки по дням), периоды 7/14/30/90 дней.
- **Журнал заданий**: поиск по документу и пользователю, фильтры по принтеру, статусу и диапазону дат, постраничный просмотр, экспорт выборки в CSV (UTF-8 BOM, разделитель `;`, CRLF — удобно для Excel).
- **Обновление в реальном времени**: push-события Wails обновляют открытый дашборд без перезагрузки страницы.
- **Системный трей**: открыть дашборд, статус мониторинга, пауза/возобновление сбора, выход; закрытие окна в трей, старт свёрнутым в трей.
- **Автозапуск** при входе в Windows (`HKCU\Software\Microsoft\Windows\CurrentVersion\Run`).
- **Уведомления Windows Toast** о сбоях принтера (Offline, PaperJam, Error, LowToner) с антиспамом и минимальным интервалом.
- **Окно настроек** прямо в приложении: автозапуск, трей, мониторинг, уведомления, сведения о файлах и БД, кнопки открытия папок.
- **Хранилище**: SQLite по умолчанию (ничего не нужно устанавливать), PostgreSQL опционально; автоматические миграции при старте.
- **Устойчивость к сбоям БД**: буфер в памяти, перелив в spill-файл, повторные попытки записи, дедупликация заданий, восстановление после перезапуска.
- **Первый запуск без настройки**: `config.yaml` встроен в бинарник и создаётся автоматически в пользовательской папке; существующий конфиг не перезаписывается.
- **Полностью локальный интерфейс**: ECharts и все ассеты встроены, CDN и локальный HTTP-сервер не используются, порты не открываются.

## Быстрый старт (Windows 10/11 x64)

1. Скачайте `PrintStat-<версия>-windows-amd64.zip` (или отдельный `.exe`) со страницы [Releases](https://github.com/Groydewut/printstat/releases) и распакуйте в любую папку. Установщик не требуется.
2. Убедитесь, что в системе есть **WebView2 Runtime** (в Windows 11 и большинстве Windows 10 он уже установлен; если окно не открывается — установите [Evergreen Runtime](https://developer.microsoft.com/microsoft-edge/webview2/)).
3. **Если журнал PrintService ещё ни разу не включался**, PrintStat при первом запуске сам покажет запрос UAC и включит канал `Microsoft-Windows-PrintService/Operational` (`collector.event_log.auto_enable: true`). Это одноразовый запрос за запуск; если отменить его или запретить политикой, приложение продолжит работать, а в окне появится баннер с кнопкой **«Включить журнал»** — нажмите её и подтвердите UAC. Если канал уже включён, права администратора не нужны. Альтернатива вручную (PowerShell от администратора):
   ```powershell
   wevtutil sl Microsoft-Windows-PrintService/Operational /e:true
   ```
4. При первом запуске автоматически создаётся `%LOCALAPPDATA%\PrintStat\config.yaml`; там же хранятся БД SQLite, логи, spill-файл и профиль WebView2. Подробнее — в [руководстве пользователя](docs/USER_GUIDE.md).
5. Напечатайте документ — данные появятся на дашборде. По умолчанию сбор начинается с текущего момента; для импорта уже накопленных событий задайте `collector.event_log.start_from: "oldest"` в `config.yaml`.

> Сборка пока не подписана кодом, поэтому Windows SmartScreen может показать предупреждение «Неизвестный издатель»: «Подробнее» → «Выполнить в любом случае».

Для полностью портативного использования положите `config.yaml` рядом с `PrintStat.exe` и укажите в нём `app.data_dir: "."` (пути к БД, логам и состоянию будут относительно папки с exe). Подробности и параметры командной строки — в [руководстве пользователя](docs/USER_GUIDE.md).

## Как это работает

```mermaid
flowchart LR
    EL["Windows Event Log<br/>PrintService: 307 / 372 / 800 / 801 / 805"] --> COL[collector]
    WMI["WMI<br/>Win32_Printer, спулер, PrintJob"] --> COL
    SNMP["SNMP<br/>уровень расходников"] --> COL
    COL --> SVC["service<br/>буфер, дедупликация, уведомления"]
    SVC --> REPO["repository<br/>миграции и запросы"]
    REPO --> DB[("SQLite / PostgreSQL")]
    SVC -- "Events.Emit" --> UI["Wails UI<br/>дашборд и журнал"]
    SVC --> NOTIFY["Windows Toast"]
    TRAY["Трей и автозапуск"] --> APP["app<br/>настройки и окно"]
    UI <--> APP
```

- `collector` читает системные источники и передаёт факты в `service`; WMI/COM работают в выделенной горутине с `runtime.LockOSThread`, подписка Event Log — через `wevtapi.dll`.
- `service` потокобезопасно принимает события, ведёт буфер/спилл при недоступной БД, пишет задания и агрегаты в одной транзакции, дедуплицирует по UID, отправляет уведомления и push-события в UI.
- `repository` реализует единый интерфейс `Store` для SQLite (`modernc.org/sqlite`, без CGO) и PostgreSQL (`pgx/v5`), хранит встроенные SQL-миграции.
- `app` управляет жизненным циклом, треем, автозапуском, настройками и биндингами Wails.

## Настройки и конфигурация

- В репозитории лежит [`config.yaml`](config.yaml) — встроенный шаблон со значениями по умолчанию и комментариями ко всем параметрам.
- При первом запуске он копируется в пользовательский путь; существующий файл не перезаписывается.
- Поиск конфигурации: `-config <путь>` → переменная `PRINTSTAT_CONFIG` → файл рядом с `PrintStat.exe` → текущий каталог → `%LOCALAPPDATA%\PrintStat\config.yaml` (на Linux/macOS для разработки — `$XDG_DATA_HOME/printstat/config.yaml`).
- Явно указанный через `-config`/`PRINTSTAT_CONFIG`, но отсутствующий файл — ошибка с подсказкой, как запустить с конфигурацией по умолчанию.
- Неизвестные ключи YAML запрещены (строгий разбор), значения проверяются при старте; понятное сообщение выводится в окно ошибки Windows и в stderr.
- Настройки из окна «Настройки» точечно меняют только соответствующие ключи в `config.yaml`, сохраняя комментарии, остальные параметры и пароль БД. Автозапуск и уведомления применяются сразу; параметры трея и автостарта мониторинга — после перезапуска (интерфейс предупреждает об этом).

Основные переменные окружения:

| Переменная | Назначение |
| --- | --- |
| `PRINTSTAT_CONFIG` | Путь к `config.yaml`, если не задан `-config`. |
| `PRINTSTAT_DB_PASSWORD` | Пароль PostgreSQL; имеет приоритет над `database.password` и никогда не записывается в конфиг из UI. |

### PostgreSQL (опционально)

По умолчанию используется SQLite в `%LOCALAPPDATA%\PrintStat\printstat.db`. Для перехода на PostgreSQL укажите в `config.yaml`:

```yaml
database:
  driver: "postgres"
  host: "127.0.0.1"
  port: 5432
  user: "printstat"
  password: ""              # лучше задать PRINTSTAT_DB_PASSWORD в окружении
  dbname: "printstat"
  sslmode: "disable"        # disable | allow | prefer | require | verify-ca | verify-full
  auto_migrate: true
```

Приложение стартует даже при временно недоступной БД: события буферизуются в памяти и spill-файле, а после восстановления связи автоматически дозаписываются. Параметры подключения и резервного копирования описаны в [руководстве пользователя](docs/USER_GUIDE.md).

## Сборка из исходников

Требования: **Go 1.26+**, **Node.js 24+** (зависимостей npm нет), **Wails CLI v2.17.0**. Для Windows-сборки дополнительных инструментов не нужно — SQLite чистый Go, Wails собирает exe без CGO.

### Windows

```powershell
go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.0
$env:PATH += ";$(go env GOPATH)\bin"

# Сборка portable exe с версией
wails build -platform windows/amd64 -nosyncgomod -ldflags "-X main.version=0.1.1"
# Результат: build\bin\PrintStat.exe
```

### Linux (для разработки)

```bash
sudo apt-get install -y libgtk-3-dev libwebkit2gtk-4.1-dev   # Debian/Ubuntu
go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.0
wails build -platform linux/amd64 -nopackage -nosyncgomod -skipbindings -tags webkit2_41
```

Linux-сборка используется для разработки интерфейса и проверки логики: источники Event Log/WMI и трей/автозапуск/проводник доступны только на Windows.

### Тесты

```bash
# Go: юнит- и интеграционные тесты (SQLite)
go test ./... -race -count=1
go vet ./...

# Фронтенд: 14 Node-тестов (форматирование, API, локализация RU/EN)
cd frontend && npm test && npm run build

# PostgreSQL-интеграция (разрушительно: очищает таблицы в указанной БД)
PRINTSTAT_TEST_DSN='postgres://user@127.0.0.1:5432/printstat_test?sslmode=disable' \
  go test ./internal/repository -count=1
```

Подробнее об архитектуре, миграциях, генерации биндингов и релизном процессе — в [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md).

## Структура проекта

```text
.
├── main.go                     # запуск: конфиг, лог, БД, Wails, встраивание config.yaml и frontend/dist
├── config.yaml                 # встроенный шаблон конфигурации со значениями по умолчанию
├── internal/
│   ├── app/                    # жизненный цикл, трей, настройки, биндинги, CSV, push-события
│   ├── collector/              # Event Log (wevtapi), WMI (go-ole), SNMP, обогащение заданий
│   ├── config/                 # строгая загрузка YAML, пути, валидация, точечное сохранение настроек
│   ├── domain/                 # модели и статусы без внешних зависимостей
│   ├── logging/                # zerolog + lumberjack
│   ├── notifications/          # Windows Toast (beeep) с антиспамом
│   ├── repository/             # Store: SQLite (modernc) и PostgreSQL (pgx), миграции, аналитика
│   └── service/                # буфер/spill, дедупликация, агрегаты, уведомления
├── migrations/                 # встроенные миграции: корень — PostgreSQL, sqlite/ — SQLite
├── frontend/
│   ├── index.html              # разметка дашборда и модального окна настроек
│   ├── src/                    # vanilla JS (ES-модули): main, api, util, charts, i18n + styles.css
│   ├── vendor/                 # локальный ECharts 5.6.0 и его лицензия Apache-2.0
│   ├── test/                   # Node-тесты (node --test)
│   ├── scripts/build.mjs       # сборка frontend/dist без бандлера
│   ├── dist/                   # собранная статика для //go:embed (коммитится)
│   └── wailsjs/                # сгенерированные Wails-биндинги и модели (коммитятся)
├── build/                      # иконки, манифест, метаданные exe; build/bin игнорируется
├── docs/                       # руководство пользователя, заметки разработчика, скриншоты
└── .github/workflows/          # CI (Linux/Windows) и Release (Windows, черновик релиза по тегу v*)
```

## Документация

- [Руководство пользователя](docs/USER_GUIDE.md) — установка, первый запуск, работа с дашбордом, трей, настройки, уведомления, PostgreSQL, резервное копирование, диагностика.
- [Заметки разработчика](docs/DEVELOPMENT.md) — архитектура, сборка, тесты, конфигурация, миграции, биндинги, релиз.
- [Участие в проекте](CONTRIBUTING.md) — как предложить изменение и что проверить перед PR.
- [Безопасность](SECURITY.md) — как сообщить об уязвимости.
- [Лицензия](LICENSE) — MIT.

## Ограничения

- Приложение читает **локальные** журнал PrintService и WMI. Задания, которые другие компьютеры отправляют напрямую на сетевой принтер, не попадут в статистику, пока PrintStat не запущен на компьютере/сервере печати, где эти задания регистрируются.
- Для сбора данных нужна Windows 10/11 x64 и включённый канал `Microsoft-Windows-PrintService/Operational`. Автовключение канала требует подтверждения UAC; если запрос отменён или запрещён, приложение работает, но новые события печати не поступают, пока канал не будет включён кнопкой «Включить журнал» или вручную `wevtutil`.
- Тонер/чернила отображаются только для принтеров, доступных по SNMP и включённых в `collector.snmp.enabled`; для остальных показывается «нет данных».
- Готового установщика (NSIS/MSI), автообновления и подписи кода пока нет — распространяется portable exe и ZIP-архив.
- PostgreSQL — внешняя зависимость, требует отдельного сервера и настроенной БД. Пароль рекомендуется передавать через `PRINTSTAT_DB_PASSWORD`.

## Лицензия

Проект распространяется по лицензии [MIT](LICENSE). Сторонние компоненты: ECharts — Apache License 2.0 ([текст](frontend/vendor/ECHARTS-LICENSE.txt)), Go-зависимости — согласно их лицензиям в `go.mod`/`go.sum` (Wails — MIT и др.).
