// Чистые функции форматирования и подготовки данных для UI PrintStat.
// Не зависят от DOM и Wails, покрыты Node-тестами (frontend/test/util.test.mjs).

const numberFormatter = new Intl.NumberFormat('ru-RU');
const decimalFormatter = new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 1 });
const dateTimeFormatter = new Intl.DateTimeFormat('ru-RU', {
  day: '2-digit', month: '2-digit', year: 'numeric',
  hour: '2-digit', minute: '2-digit', second: '2-digit',
});
const fullDateFormatter = new Intl.DateTimeFormat('ru-RU', {
  day: '2-digit', month: '2-digit', year: 'numeric',
});
const dayMonthFormatter = new Intl.DateTimeFormat('ru-RU', {
  day: '2-digit', month: '2-digit',
});

export function formatNumber(value) {
  const n = Number(value);
  return Number.isFinite(n) ? numberFormatter.format(n) : '0';
}

export function formatBytes(bytes) {
  const n = Number(bytes);
  if (!Number.isFinite(n) || n <= 0) return '0 Б';
  const units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ'];
  let value = n;
  let i = 0;
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024;
    i += 1;
  }
  const digits = i === 0 ? 0 : value >= 100 ? 0 : value >= 10 ? 1 : 2;
  return `${decimalFormatter.format(Number(value.toFixed(digits)))} ${units[i]}`;
}

export function formatDuration(ms) {
  if (ms === null || ms === undefined || ms === '') return '—';
  const n = Number(ms);
  if (!Number.isFinite(n) || n < 0) return '—';
  if (n < 1000) return `${Math.round(n)} мс`;
  if (n < 60000) return `${decimalFormatter.format(n / 1000)} с`;
  const totalSec = Math.round(n / 1000);
  const minutes = Math.floor(totalSec / 60);
  const seconds = totalSec % 60;
  return seconds ? `${minutes} мин ${seconds} с` : `${minutes} мин`;
}

export function startOfLocalDay(date) {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate());
}

export function addDays(date, delta) {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate() + delta);
}

export function toDateInput(date) {
  const y = date.getFullYear();
  const m = String(date.getMonth() + 1).padStart(2, '0');
  const d = String(date.getDate()).padStart(2, '0');
  return `${y}-${m}-${d}`;
}

export function parseDateInput(value) {
  if (typeof value !== 'string') return null;
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(value.trim());
  if (!match) return null;
  const y = Number(match[1]);
  const m = Number(match[2]);
  const d = Number(match[3]);
  const date = new Date(y, m - 1, d);
  if (date.getFullYear() !== y || date.getMonth() !== m - 1 || date.getDate() !== d) return null;
  return date;
}

export function formatDateTime(value) {
  if (!value) return '—';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return '—';
  return dateTimeFormatter.format(date);
}

export function formatFullDate(value) {
  if (!value) return '';
  const date = typeof value === 'string' ? (parseDateInput(value) ?? new Date(value)) : new Date(value);
  if (Number.isNaN(date.getTime())) return '';
  return fullDateFormatter.format(date);
}

export function formatChartDate(value) {
  if (!value) return '';
  const date = typeof value === 'string' ? (parseDateInput(value) ?? new Date(value)) : new Date(value);
  if (Number.isNaN(date.getTime())) return '';
  return dayMonthFormatter.format(date);
}

export function clampPeriodDays(value) {
  const n = Number(value);
  if (!Number.isFinite(n)) return 30;
  return Math.min(366, Math.max(1, Math.round(n)));
}

export function periodOptions(defaultDays) {
  const presets = [7, 14, 30, 90];
  const def = clampPeriodDays(defaultDays);
  return [...new Set([...presets, def])].sort((a, b) => a - b);
}

// periodRange возвращает диапазон последних days календарных дней (включая сегодня):
// fromDate..toDate — для дневной статистики (включительно), [fromIso, toIso) —
// полуоткрытый интервал для топов (toIso — полночь следующего дня).
export function periodRange(days, now = new Date()) {
  const n = clampPeriodDays(days);
  const today = startOfLocalDay(now);
  const fromDate = addDays(today, -(n - 1));
  const toDate = today;
  const toExclusive = addDays(today, 1);
  return {
    days: n,
    fromDate,
    toDate,
    fromInput: toDateInput(fromDate),
    toInput: toDateInput(toDate),
    fromIso: fromDate.toISOString(),
    toIso: toExclusive.toISOString(),
  };
}

// buildJobFilter преобразует состояние формы в JobFilterDTO (snake_case —
// имена json-тегов Go-структуры). Даты: from — начало дня, to — начало
// следующего дня (диапазон [from, to) в бэкенде).
export function buildJobFilter(options = {}) {
  const filter = {
    printer_id: Number(options.printerId) || 0,
    user_name: '',
    search: String(options.search ?? '').trim(),
    status: String(options.status ?? '').trim(),
    from: '',
    to: '',
    limit: Number(options.limit) || 0,
    offset: Number(options.offset) || 0,
  };
  const fromDate = parseDateInput(options.from);
  if (fromDate) filter.from = fromDate.toISOString();
  const toDate = parseDateInput(options.to);
  if (toDate) filter.to = addDays(toDate, 1).toISOString();
  return filter;
}

// buildSettingsUpdate приводит значения формы настроек к SettingsUpdateDTO
// (snake_case — имена json-тегов Go-структуры).
export function buildSettingsUpdate(values = {}) {
  return {
    autostart: Boolean(values.autostart),
    tray_enabled: Boolean(values.trayEnabled),
    start_minimized: Boolean(values.startMinimized),
    close_to_tray: Boolean(values.closeToTray),
    notifications_enabled: Boolean(values.notificationsEnabled),
    collector_auto_start: Boolean(values.collectorAutoStart),
  };
}

// describeDBTarget возвращает понятное описание хранилища для экрана настроек.
export function describeDBTarget(settings = {}) {
  const target = String(settings.db_target ?? '').trim();
  if (settings.db_driver === 'postgres') {
    return target ? `PostgreSQL · ${target}` : 'PostgreSQL';
  }
  if (settings.db_driver === 'sqlite') {
    return target ? `SQLite · ${target}` : 'SQLite';
  }
  return target || '—';
}

const PRINTER_STATUS_LABELS = {
  Online: 'В сети',
  Busy: 'Занят',
  LowToner: 'Низкий тонер',
  PaperJam: 'Засор бумаги',
  Error: 'Ошибка',
  Offline: 'Не в сети',
  Unknown: 'Неизвестно',
};

const PRINTER_STATUS_CLASSES = {
  Online: 'ok',
  Busy: 'info',
  LowToner: 'warn',
  PaperJam: 'danger',
  Error: 'danger',
  Offline: 'danger',
  Unknown: 'muted',
};

const JOB_STATUS_LABELS = {
  Completed: 'Завершено',
  Failed: 'Ошибка',
  Cancelled: 'Отменено',
  Unknown: 'Неизвестно',
};

const JOB_STATUS_CLASSES = {
  Completed: 'ok',
  Failed: 'danger',
  Cancelled: 'warn',
  Unknown: 'muted',
};

export function printerStatusLabel(status) {
  return PRINTER_STATUS_LABELS[status] || status || 'Неизвестно';
}

export function printerStatusClass(status) {
  return PRINTER_STATUS_CLASSES[status] || 'muted';
}

export function jobStatusLabel(status) {
  return JOB_STATUS_LABELS[status] || status || 'Неизвестно';
}

export function jobStatusClass(status) {
  return JOB_STATUS_CLASSES[status] || 'muted';
}

export function tonerClass(level) {
  if (level === null || level === undefined) return 'muted';
  const n = Number(level);
  if (!Number.isFinite(n)) return 'muted';
  if (n <= 10) return 'danger';
  if (n <= 30) return 'warn';
  return 'ok';
}

export function tonerWidth(level) {
  if (level === null || level === undefined) return 0;
  const n = Number(level);
  if (!Number.isFinite(n)) return 0;
  return Math.min(100, Math.max(0, n));
}

export function esc(value) {
  return String(value ?? '').replace(/[&<>"']/g, (ch) => ({
    '&': '&amp;',
    '<': '&lt;',
    '>': '&gt;',
    '"': '&quot;',
    "'": '&#39;',
  }[ch]));
}
