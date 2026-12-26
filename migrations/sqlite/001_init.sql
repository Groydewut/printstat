-- ============================================================================
-- PrintStat — sqlite/001_init.sql
-- Базовая схема SQLite 3.35+ (встроенный движок modernc.org/sqlite).
--
-- Файл накатывается приложением в одной транзакции (internal/repository/migrate_sqlite.go),
-- поэтому BEGIN/COMMIT здесь намеренно отсутствуют.
--
-- Соглашения:
--   * моменты времени хранятся как INTEGER — микросекунды Unix UTC;
--   * календарные даты (daily_stats.date) — TEXT 'YYYY-MM-DD' в часовом поясе приложения;
--   * булевы значения — INTEGER 0/1;
--   * статусы принтеров: Online | Offline | Error | PaperJam | LowToner | Busy | Unknown;
--   * статусы заданий: Completed | Failed | Cancelled | Unknown.
-- ============================================================================

-- ----------------------------------------------------------------------------
-- printers — справочник принтеров + последнее известное состояние
-- ----------------------------------------------------------------------------
CREATE TABLE printers (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    name              TEXT    NOT NULL,
    port_name         TEXT    NOT NULL DEFAULT '',
    driver_name       TEXT    NOT NULL DEFAULT '',
    is_network        INTEGER NOT NULL DEFAULT 0 CHECK (is_network IN (0, 1)),
    ip_address        TEXT,
    is_default        INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),

    -- актуальный снимок состояния (история переходов — в printer_events)
    current_status    TEXT    NOT NULL DEFAULT 'Unknown',
    status_error_code INTEGER NOT NULL DEFAULT 0,
    toner_level       INTEGER,
    last_seen_at      INTEGER,

    created_at        INTEGER NOT NULL DEFAULT 0,
    updated_at        INTEGER NOT NULL DEFAULT 0,

    CONSTRAINT printers_name_key UNIQUE (name),
    CONSTRAINT printers_name_check
        CHECK (trim(name) <> ''),
    CONSTRAINT printers_status_check
        CHECK (current_status IN ('Online', 'Offline', 'Error', 'PaperJam', 'LowToner', 'Busy', 'Unknown')),
    CONSTRAINT printers_status_error_code_check
        CHECK (status_error_code >= 0),
    CONSTRAINT printers_toner_level_check
        CHECK (toner_level IS NULL OR toner_level BETWEEN 0 AND 100)
);

-- ----------------------------------------------------------------------------
-- print_jobs — история заданий печати (Event ID 307/372 + Win32_PrintJob)
-- ----------------------------------------------------------------------------
CREATE TABLE print_jobs (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    job_uid       TEXT    NOT NULL,
    printer_id    INTEGER NOT NULL REFERENCES printers (id) ON DELETE CASCADE,

    spool_job_id  INTEGER,                 -- Job ID спулера (Event 307 Param1, Win32_PrintJob.JobId)
    user_name     TEXT    NOT NULL DEFAULT '',
    document_name TEXT    NOT NULL DEFAULT '',
    pages         INTEGER NOT NULL DEFAULT 0,   -- страниц в задании без учёта копий (307 Param8)
    copies        INTEGER NOT NULL DEFAULT 1,
    total_pages   INTEGER GENERATED ALWAYS AS (pages * copies) STORED, -- физических страниц
    size_bytes    INTEGER NOT NULL DEFAULT 0,
    is_color      INTEGER NOT NULL DEFAULT 0 CHECK (is_color IN (0, 1)),
    status        TEXT    NOT NULL DEFAULT 'Completed',
    duration_ms   INTEGER,                 -- длительность печати, если известна
    machine_name  TEXT    NOT NULL DEFAULT '', -- компьютер-источник задания (307 Param4)
    printed_at    INTEGER NOT NULL,        -- время завершения/ошибки задания, Unix µs UTC
    created_at    INTEGER NOT NULL DEFAULT 0,

    CONSTRAINT print_jobs_job_uid_key UNIQUE (job_uid),
    CONSTRAINT print_jobs_job_uid_check CHECK (trim(job_uid) <> ''),
    CONSTRAINT print_jobs_pages_check CHECK (pages >= 0),
    CONSTRAINT print_jobs_copies_check CHECK (copies > 0),
    CONSTRAINT print_jobs_size_bytes_check CHECK (size_bytes >= 0),
    CONSTRAINT print_jobs_duration_ms_check CHECK (duration_ms IS NULL OR duration_ms >= 0),
    CONSTRAINT print_jobs_status_check
        CHECK (status IN ('Completed', 'Failed', 'Cancelled', 'Unknown'))
);

-- ----------------------------------------------------------------------------
-- printer_events — журнал событий/ошибок принтеров
-- ----------------------------------------------------------------------------
CREATE TABLE printer_events (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    event_uid   TEXT,                 -- стабильный ID источника; NULL не конфликтует в UNIQUE
    printer_id  INTEGER NOT NULL REFERENCES printers (id) ON DELETE CASCADE,
    event_type  TEXT    NOT NULL,     -- Offline | Online | Error | PaperJam | LowToner | PrintFailed | ...
    error_code  INTEGER NOT NULL DEFAULT 0,
    message     TEXT    NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL DEFAULT 0,

    CONSTRAINT printer_events_event_uid_key UNIQUE (event_uid),
    CONSTRAINT printer_events_error_code_check CHECK (error_code >= 0),
    CONSTRAINT printer_events_event_type_check CHECK (trim(event_type) <> '')
);

-- ----------------------------------------------------------------------------
-- daily_stats — предагрегированная статистика по дням (UPSERT из сервиса)
-- Инкременты выполняются в той же транзакции, что и вставка задания,
-- поэтому повторная обработка одного job_uid не удваивает счётчики.
-- ----------------------------------------------------------------------------
CREATE TABLE daily_stats (
    date         TEXT    NOT NULL CHECK (date GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'),
    printer_id   INTEGER NOT NULL REFERENCES printers (id) ON DELETE CASCADE,
    total_pages  INTEGER NOT NULL DEFAULT 0,
    color_pages  INTEGER NOT NULL DEFAULT 0,
    bw_pages     INTEGER NOT NULL DEFAULT 0,
    jobs_count   INTEGER NOT NULL DEFAULT 0,
    errors_count INTEGER NOT NULL DEFAULT 0,
    updated_at   INTEGER NOT NULL DEFAULT 0,

    PRIMARY KEY (date, printer_id),
    CONSTRAINT daily_stats_total_pages_check  CHECK (total_pages >= 0),
    CONSTRAINT daily_stats_color_pages_check  CHECK (color_pages >= 0),
    CONSTRAINT daily_stats_bw_pages_check     CHECK (bw_pages >= 0),
    CONSTRAINT daily_stats_jobs_count_check   CHECK (jobs_count >= 0),
    CONSTRAINT daily_stats_errors_count_check CHECK (errors_count >= 0)
);

-- ----------------------------------------------------------------------------
-- Индексы под запросы дашборда, журнала и аналитики
-- ----------------------------------------------------------------------------
CREATE INDEX idx_print_jobs_printed_at
    ON print_jobs (printed_at DESC);

CREATE INDEX idx_print_jobs_printer_printed_at
    ON print_jobs (printer_id, printed_at DESC);

CREATE INDEX idx_print_jobs_user_printed_at
    ON print_jobs (user_name, printed_at DESC);

CREATE INDEX idx_print_jobs_failed_printed_at
    ON print_jobs (printed_at DESC)
    WHERE status = 'Failed';

CREATE INDEX idx_printer_events_printer_created_at
    ON printer_events (printer_id, created_at DESC);

CREATE INDEX idx_printer_events_type_created_at
    ON printer_events (event_type, created_at DESC);

CREATE INDEX idx_printer_events_created_at
    ON printer_events (created_at DESC);

CREATE INDEX idx_daily_stats_printer_date
    ON daily_stats (printer_id, date DESC);

CREATE INDEX idx_printers_network
    ON printers (is_network)
    WHERE is_network = 1;
