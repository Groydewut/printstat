// Точка входа UI PrintStat: загрузка данных через Wails-биндинги,
// отрисовка KPI/таблиц, фильтры журнала, экспорт CSV и push-обновления.

import { api, bindingsReady, onEvent } from './api.js';
import { createCharts } from './charts.js';
import {
  buildJobFilter,
  buildSettingsUpdate,
  clampPeriodDays,
  describeDBTarget,
  esc,
  formatBytes,
  formatDateTime,
  formatDuration,
  formatNumber,
  jobStatusClass,
  jobStatusLabel,
  periodOptions,
  periodRange,
  printerStatusClass,
  printerStatusLabel,
  tonerClass,
  tonerWidth,
} from './util.js';

const $ = (id) => document.getElementById(id);

const state = {
  info: null,
  periodDays: 30,
  status: null,
  printers: [],
  jobs: { items: [], total: 0, limit: 50, offset: 0 },
  filters: { search: '', printerId: 0, status: '', from: '', to: '' },
  charts: null,
  refreshing: false,
  pendingRefresh: false,
  jobsSeq: 0,
  dashboardSeq: 0,
  settings: null,
  settingsOpen: false,
  settingsBusy: false,
  timers: { status: null, auto: null, refresh: null, search: null },
};

let settingsReturnFocus = null;

// ---------------------------------------------------------------------------
// Уведомления и ошибки
// ---------------------------------------------------------------------------

function toast(message, kind = 'info') {
  const container = $('toast-container');
  if (!container) return;
  while (container.children.length >= 4) container.firstElementChild.remove();
  const el = document.createElement('div');
  el.className = `toast ${kind}`;
  el.textContent = String(message ?? '');
  container.appendChild(el);
  setTimeout(() => el.remove(), 4500);
}

function showBanner(messages) {
  const el = $('banner-error');
  if (!el) return;
  const list = (messages || []).filter(Boolean);
  if (list.length === 0) {
    el.classList.add('hidden');
    el.innerHTML = '';
    return;
  }
  el.innerHTML = `<strong>Не удалось загрузить часть данных:</strong>${list
    .map((m) => `<div>• ${esc(m)}</div>`)
    .join('')}`;
  el.classList.remove('hidden');
}

// ---------------------------------------------------------------------------
// Статус приложения
// ---------------------------------------------------------------------------

function setBadge(el, cls, text) {
  if (!el) return;
  el.className = `pill ${cls}`;
  const textEl = el.querySelector('span:last-child');
  if (textEl) textEl.textContent = text;
}

function renderStatus(st) {
  if (!st) return;
  state.status = st;

  const monBadge = $('badge-monitoring');
  if (!st.monitoring_available) {
    setBadge(monBadge, 'muted', 'Сбор недоступен');
  } else if (st.monitoring) {
    setBadge(monBadge, 'ok', 'Мониторинг активен');
  } else {
    setBadge(monBadge, 'warn', 'Мониторинг на паузе');
  }

  const dbBadge = $('badge-db');
  if (st.db_ready) {
    setBadge(dbBadge, 'ok', 'БД: подключена');
  } else if (st.service_running) {
    setBadge(dbBadge, 'warn', 'БД: подключение…');
  } else {
    setBadge(dbBadge, 'danger', 'БД: недоступна');
  }

  const buffered = (Number(st.pending_queued) || 0) + (Number(st.spilled) || 0);
  const dropped = Number(st.dropped) || 0;
  const bufBadge = $('badge-buffer');
  if (buffered > 0 || dropped > 0) {
    let text = `Буфер: ${formatNumber(buffered)}`;
    if (dropped > 0) text += ` · потерь: ${formatNumber(dropped)}`;
    setBadge(bufBadge, dropped > 0 ? 'danger' : 'warn', text);
    bufBadge.title = `В памяти: ${formatNumber(st.pending_queued)}; в spill-файле: ${formatNumber(st.spilled)} (${formatBytes(st.spill_pending_bytes)}); потеряно: ${formatNumber(dropped)}`;
    bufBadge.classList.remove('hidden');
  } else {
    bufBadge.classList.add('hidden');
  }

  const btn = $('btn-toggle-monitoring');
  if (btn) {
    if (!st.monitoring_available) {
      btn.disabled = true;
      btn.textContent = 'Недоступно';
      btn.title = 'Сборщик данных недоступен';
    } else {
      btn.disabled = false;
      btn.textContent = st.monitoring ? 'Пауза' : 'Возобновить';
      btn.title = st.monitoring ? 'Приостановить сбор статистики' : 'Возобновить сбор статистики';
    }
  }

}

function applyInfo(info) {
  state.info = info;
  document.title = info.title || 'PrintStat — статистика печати';
  const footer = $('footer-info');
  if (footer) {
    const parts = [info.name || 'PrintStat'];
    if (info.version) parts.push(`v${info.version}`);
    if (info.timezone) parts.push(`часовой пояс: ${info.timezone}`);
    footer.textContent = parts.join(' · ');
    footer.title = info.config_path ? `Конфигурация: ${info.config_path}` : '';
  }
  state.periodDays = clampPeriodDays(info.dashboard_days);
  state.jobs.limit = Number(info.jobs_page_size) > 0 ? Number(info.jobs_page_size) : 50;
  renderPeriodSwitch();
}

// ---------------------------------------------------------------------------
// Настройки
// ---------------------------------------------------------------------------

function setSettingsError(message) {
  const el = $('settings-error');
  if (!el) return;
  const text = String(message ?? '').trim();
  el.textContent = text;
  el.classList.toggle('hidden', !text);
}

function setPathValue(id, value, emptyText) {
  const el = $(id);
  if (!el) return;
  const text = String(value ?? '').trim();
  el.textContent = text || emptyText;
  el.title = text || '';
  el.classList.toggle('is-empty', !text);
}

function syncSettingsDisabled() {
  const loaded = Boolean(state.settings);
  const busy = state.settingsBusy;
  const form = $('settings-form');
  if (form) {
    for (const control of form.querySelectorAll('input')) {
      control.disabled =
        busy || !loaded || (control.id === 'set-autostart' && !state.settings?.autostart_supported);
    }
  }
  const save = $('btn-settings-save');
  if (save) save.disabled = busy || !loaded;
  const openButtons = [
    ['btn-open-config', state.settings?.config_path],
    ['btn-open-data', state.settings?.data_dir],
    ['btn-open-log', state.settings?.log_file],
  ];
  for (const [id, value] of openButtons) {
    const btn = $(id);
    if (btn) btn.disabled = !loaded || !String(value ?? '').trim();
  }
}

function applySettings(st) {
  const s = st || {};
  state.settings = s;
  $('set-autostart').checked = Boolean(s.autostart);
  $('set-tray-enabled').checked = Boolean(s.tray_enabled);
  $('set-start-minimized').checked = Boolean(s.start_minimized);
  $('set-close-to-tray').checked = Boolean(s.close_to_tray);
  $('set-collector-auto').checked = Boolean(s.collector_auto_start);
  $('set-notifications').checked = Boolean(s.notifications_enabled);

  const hint = $('set-autostart-hint');
  if (hint) {
    hint.textContent = s.autostart_supported
      ? 'Автозапуск через реестр текущего пользователя'
      : 'Автозапуск доступен только в Windows';
  }

  setPathValue('set-config-path', s.config_path, 'не задана');
  setPathValue('set-data-dir', s.data_dir, 'не задана');
  setPathValue('set-log-file', s.log_file, 'запись в файл отключена');

  const db = $('set-db-info');
  if (db) {
    const text = describeDBTarget(s);
    db.textContent = text;
    db.title = text;
    db.classList.toggle('is-empty', text === '—');
  }
  syncSettingsDisabled();
}

function readSettingsForm() {
  return {
    autostart: Boolean($('set-autostart')?.checked),
    trayEnabled: Boolean($('set-tray-enabled')?.checked),
    startMinimized: Boolean($('set-start-minimized')?.checked),
    closeToTray: Boolean($('set-close-to-tray')?.checked),
    notificationsEnabled: Boolean($('set-notifications')?.checked),
    collectorAutoStart: Boolean($('set-collector-auto')?.checked),
  };
}

async function loadSettings() {
  if (!bindingsReady()) {
    state.settings = null;
    syncSettingsDisabled();
    setSettingsError('Wails-биндинги недоступны — настройки можно изменить только в config.yaml');
    return;
  }
  state.settings = null;
  setSettingsError('');
  const loading = $('settings-loading');
  if (loading) loading.classList.remove('hidden');
  syncSettingsDisabled();
  try {
    const st = await api.getSettings();
    applySettings(st);
  } catch (err) {
    setSettingsError(`Не удалось загрузить настройки: ${err.message}`);
  } finally {
    if (loading) loading.classList.add('hidden');
    syncSettingsDisabled();
  }
}

async function openSettings() {
  if (state.settingsOpen) return;
  const modal = $('settings-modal');
  if (!modal) return;
  state.settingsOpen = true;
  settingsReturnFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  modal.classList.remove('hidden');
  modal.setAttribute('aria-hidden', 'false');
  document.body.classList.add('modal-open');
  await loadSettings();
  if (state.settingsOpen) $('btn-settings-close')?.focus();
}

function closeSettings() {
  if (!state.settingsOpen) return;
  state.settingsOpen = false;
  state.settingsBusy = false;
  state.settings = null;
  const modal = $('settings-modal');
  if (modal) {
    modal.classList.add('hidden');
    modal.setAttribute('aria-hidden', 'true');
  }
  document.body.classList.remove('modal-open');
  setSettingsError('');
  const save = $('btn-settings-save');
  if (save) save.textContent = 'Сохранить';
  if (settingsReturnFocus && typeof settingsReturnFocus.focus === 'function') {
    settingsReturnFocus.focus();
  }
  settingsReturnFocus = null;
}

function requestCloseSettings() {
  if (state.settingsBusy) return;
  closeSettings();
}

async function onSettingsSubmit(ev) {
  ev.preventDefault();
  if (state.settingsBusy || !state.settings) return;
  const save = $('btn-settings-save');
  const label = save?.textContent || 'Сохранить';
  setSettingsError('');
  state.settingsBusy = true;
  if (save) save.textContent = 'Сохранение…';
  syncSettingsDisabled();

  let saved = null;
  let savedOk = false;
  let saveError = null;
  try {
    saved = await api.saveSettings(buildSettingsUpdate(readSettingsForm()));
    savedOk = true;
  } catch (err) {
    saveError = err?.message || 'не удалось сохранить настройки';
  }

  state.settingsBusy = false;
  if (save) save.textContent = label;
  if (savedOk) {
    closeSettings();
    toast('Настройки сохранены', 'ok');
    if (saved?.restart_required) {
      toast('Настройки трея и автостарта мониторинга вступят в силу после перезапуска', 'warn');
    }
    return;
  }

  // Файл мог быть уже записан (например, не удалось применить автозапуск):
  // перечитываем фактическое состояние, чтобы форма не расходилась с config.yaml.
  try {
    const actual = await api.getSettings();
    applySettings(actual);
  } catch {
    syncSettingsDisabled();
  }
  setSettingsError(saveError || 'не удалось сохранить настройки');
}

async function openSettingsFolder(action, label) {
  setSettingsError('');
  try {
    await action();
  } catch (err) {
    const message = err?.message || `не удалось открыть ${label}`;
    setSettingsError(message);
    toast(message, 'error');
  }
}

function trapSettingsFocus(ev) {
  const modal = document.querySelector('#settings-modal .modal');
  if (!modal) return;
  const focusable = [...modal.querySelectorAll('button, input, select, textarea, [tabindex]:not([tabindex="-1"])')]
    .filter((el) => !el.disabled && !el.hidden);
  if (focusable.length === 0) return;
  const first = focusable[0];
  const last = focusable[focusable.length - 1];
  if (!modal.contains(document.activeElement)) {
    ev.preventDefault();
    first.focus();
    return;
  }
  if (ev.shiftKey && document.activeElement === first) {
    ev.preventDefault();
    last.focus();
  } else if (!ev.shiftKey && document.activeElement === last) {
    ev.preventDefault();
    first.focus();
  }
}

// ---------------------------------------------------------------------------
// KPI и графики
// ---------------------------------------------------------------------------

function renderKPI(ov) {
  $('kpi-today').textContent = formatNumber(ov.today_pages);
  $('kpi-month').textContent = formatNumber(ov.month_pages);
  $('kpi-total').textContent = formatNumber(ov.total_pages);
  $('kpi-printers').textContent = `${formatNumber(ov.active_printers)} / ${formatNumber(ov.printers_total)}`;
  $('kpi-printers-sub').textContent = `из ${formatNumber(ov.printers_total)} принтеров доступны`;
  $('kpi-errors').textContent = formatNumber(ov.errors_24h);
  $('kpi-avg-duration').textContent =
    Number(ov.avg_duration_ms) > 0 ? formatDuration(ov.avg_duration_ms) : '—';
}

function renderPeriodSwitch() {
  const container = $('period-switch');
  if (!container) return;
  const options = periodOptions(state.info?.dashboard_days ?? 30);
  container.innerHTML = options
    .map((days) => {
      const active = days === state.periodDays;
      return `<button type="button" class="seg-btn${active ? ' is-active' : ''}" data-days="${days}" aria-pressed="${active}">${days} дн.</button>`;
    })
    .join('');
}

async function loadDashboard() {
  const seq = ++state.dashboardSeq;
  const range = periodRange(state.periodDays, new Date());
  const topLimit = Number(state.info?.top_limit) > 0 ? Number(state.info.top_limit) : 10;

  const [ov, daily, hourly, users, printersTop] = await Promise.allSettled([
    api.getOverviewKPI(),
    api.getDailyStats(range.fromInput, range.toInput, 0),
    api.getHourlyStats(24, 0),
    api.getTopUsers(topLimit, range.fromIso, range.toIso),
    api.getTopPrinters(topLimit, range.fromIso, range.toIso),
  ]);
  if (seq !== state.dashboardSeq) return; // устаревший ответ (переключили период)

  const errors = [];
  if (ov.status === 'fulfilled') renderKPI(ov.value);
  else errors.push(ov.reason?.message || 'ошибка KPI');

  const charts = state.charts;
  let bwTotal = 0;
  let colorTotal = 0;
  if (daily.status === 'fulfilled') {
    const rows = daily.value || [];
    for (const r of rows) {
      bwTotal += Number(r.bw_pages) || 0;
      colorTotal += Number(r.color_pages) || 0;
    }
    charts?.setDaily(rows);
    charts?.setErrors(rows);
  } else {
    errors.push(daily.reason?.message || 'ошибка дневной статистики');
  }
  charts?.setColorTotals(bwTotal, colorTotal);

  if (hourly.status === 'fulfilled') charts?.setHourly(hourly.value || []);
  else errors.push(hourly.reason?.message || 'ошибка почасовой статистики');

  if (users.status === 'fulfilled') charts?.setTopUsers(users.value || []);
  else errors.push(users.reason?.message || 'ошибка топа пользователей');

  if (printersTop.status === 'fulfilled') charts?.setTopPrinters(printersTop.value || []);
  else errors.push(printersTop.reason?.message || 'ошибка топа принтеров');

  if (errors.length > 0) throw new Error(errors.join('; '));
}

// ---------------------------------------------------------------------------
// Принтеры
// ---------------------------------------------------------------------------

function renderPrinterRow(p) {
  const status = p.current_status || 'Unknown';
  const statusCls = printerStatusClass(status);
  const errorSub = p.status_error_code
    ? `<span class="cell-sub">код ошибки: ${esc(p.status_error_code)}</span>`
    : '';
  const hasToner = p.toner_level !== null && p.toner_level !== undefined;
  const toner = hasToner
    ? `<div class="toner ${tonerClass(p.toner_level)}"><div class="toner-bar"><div class="toner-fill" style="width:${tonerWidth(p.toner_level)}%"></div></div><span class="toner-value">${Math.round(Number(p.toner_level))}%</span></div>`
    : '<span class="muted">нет данных</span>';
  const network = p.is_network
    ? `Сетевой${p.ip_address ? `<span class="cell-sub">${esc(p.ip_address)}</span>` : ''}`
    : 'Локальный';
  const portSub = p.port_name ? `<span class="cell-sub">${esc(p.port_name)}</span>` : '';
  return `<tr>
    <td><span class="cell-strong">${esc(p.name)}</span>${p.is_default ? '<span class="tag">по умолчанию</span>' : ''}${portSub}</td>
    <td><span class="badge ${statusCls}">${esc(printerStatusLabel(status))}</span>${errorSub}</td>
    <td>${toner}</td>
    <td>${network}</td>
    <td>${esc(p.driver_name || '—')}</td>
    <td class="cell-nowrap">${esc(p.last_seen_at ? formatDateTime(p.last_seen_at) : '—')}</td>
  </tr>`;
}

function renderPrinters() {
  const rows = state.printers || [];
  const tbody = $('printers-body');
  tbody.innerHTML = rows.map(renderPrinterRow).join('');
  const empty = rows.length === 0;
  $('printers-empty').classList.toggle('hidden', !empty);
  tbody.closest('.table-scroll')?.classList.toggle('hidden', empty);
  $('printers-sub').textContent = empty
    ? 'Актуальное состояние устройств'
    : `Устройств: ${formatNumber(rows.length)} · активных: ${formatNumber(rows.filter((p) => p.current_status === 'Online').length)}`;

  const sel = $('filter-printer');
  const current = Number(sel.value) || 0;
  sel.innerHTML =
    '<option value="0">Все принтеры</option>' +
    rows
      .map((p) => `<option value="${Number(p.id)}">${esc(p.name)}</option>`)
      .join('');
  const stillExists = rows.some((p) => Number(p.id) === current);
  sel.value = stillExists ? String(current) : '0';
  if (!stillExists && state.filters.printerId === current) state.filters.printerId = 0;
}

async function loadPrinters() {
  const rows = await api.getPrinters();
  state.printers = Array.isArray(rows) ? rows : [];
  renderPrinters();
}

// ---------------------------------------------------------------------------
// Журнал заданий
// ---------------------------------------------------------------------------

function readFilters() {
  state.filters = {
    search: $('filter-search').value.trim(),
    printerId: Number($('filter-printer').value) || 0,
    status: $('filter-status').value,
    from: $('filter-from').value,
    to: $('filter-to').value,
  };
  return state.filters;
}

function renderJobRow(j) {
  const cls = jobStatusClass(j.status);
  const total = Number(j.total_pages) || 0;
  const copies = Number(j.copies) || 1;
  const pagesCell =
    copies > 1
      ? `<span class="cell-strong">${formatNumber(total)}</span><span class="cell-sub">${formatNumber(j.pages)} × ${formatNumber(copies)}</span>`
      : formatNumber(total);
  const colorCell = j.is_color
    ? '<span class="badge info">Цветная</span>'
    : '<span class="badge muted">Ч/Б</span>';
  const doc = j.document_name || 'Без названия';
  return `<tr>
    <td class="cell-nowrap">${esc(formatDateTime(j.printed_at))}</td>
    <td class="doc-cell"><span class="doc-name" title="${esc(doc)}">${esc(doc)}</span><span class="cell-sub">${esc(j.machine_name || '')}</span></td>
    <td>${esc(j.user_name || '—')}</td>
    <td>${esc(j.printer_name || '—')}</td>
    <td><span class="badge ${cls}">${esc(jobStatusLabel(j.status))}</span></td>
    <td class="num">${pagesCell}</td>
    <td class="num">${colorCell}</td>
    <td class="num">${esc(formatBytes(j.size_bytes))}</td>
    <td class="num">${esc(formatDuration(j.duration_ms))}</td>
  </tr>`;
}

function renderJobs() {
  const { items, total, offset } = state.jobs;
  const empty = items.length === 0;
  const tbody = $('jobs-body');
  tbody.innerHTML = items.map(renderJobRow).join('');
  $('jobs-empty').classList.toggle('hidden', !empty);
  tbody.closest('.table-scroll')?.classList.toggle('hidden', empty);

  $('jobs-sub').textContent = `Найдено заданий: ${formatNumber(total)}`;
  $('jobs-prev').disabled = offset <= 0;
  $('jobs-next').disabled = empty || offset + items.length >= total;
  if (total === 0) {
    $('jobs-page-info').textContent = 'Нет записей';
  } else {
    const from = offset + 1;
    const to = offset + items.length;
    $('jobs-page-info').textContent = `Записи ${formatNumber(from)}–${formatNumber(to)} из ${formatNumber(total)}`;
  }
}

function validateDateRange() {
  const { from, to } = state.filters;
  if (from && to && from > to) {
    throw new Error('Дата начала не может быть позже даты окончания');
  }
}

async function loadJobsPage(offset) {
  validateDateRange();
  const seq = ++state.jobsSeq;
  const limit = Number(state.info?.jobs_page_size) > 0 ? Number(state.info.jobs_page_size) : state.jobs.limit;
  const safeOffset = Math.max(0, Number(offset) || 0);
  const filter = buildJobFilter({ ...state.filters, limit, offset: safeOffset });
  let page;
  try {
    page = await api.getJobs(filter);
  } catch (err) {
    if (seq === state.jobsSeq) throw err;
    return;
  }
  if (seq !== state.jobsSeq) return; // устаревший ответ

  const items = Array.isArray(page.items) ? page.items : [];
  const total = Number(page.total) || 0;
  // Если страница оказалась за пределами результата (например, после смены фильтра
  // или удаления записей) — возвращаемся на первую страницу.
  if (items.length === 0 && total > 0 && safeOffset > 0) {
    return loadJobsPage(0);
  }
  state.jobs = {
    items,
    total,
    limit: Number(page.limit) || limit,
    offset: Number(page.offset) || safeOffset,
  };
  renderJobs();
}

async function onFiltersSubmit() {
  readFilters();
  clearTimeout(state.timers.search);
  try {
    await loadJobsPage(0);
    showBanner([]);
  } catch (err) {
    toast(err.message, 'error');
    showBanner([err.message]);
  }
}

function onFiltersReset() {
  $('filter-search').value = '';
  $('filter-printer').value = '0';
  $('filter-status').value = '';
  $('filter-from').value = '';
  $('filter-to').value = '';
  state.filters = { search: '', printerId: 0, status: '', from: '', to: '' };
  onFiltersSubmit();
}

async function onExportCSV() {
  const btn = $('btn-export');
  btn.disabled = true;
  try {
    readFilters();
    validateDateRange();
    const filter = buildJobFilter({ ...state.filters, limit: 0, offset: 0 });
    const path = await api.exportJobsCSV(filter);
    if (path) toast(`Журнал сохранён: ${path}`, 'ok');
    else toast('Экспорт отменён', 'warn');
  } catch (err) {
    toast(err.message, 'error');
    showBanner([err.message]);
  } finally {
    btn.disabled = false;
  }
}

// ---------------------------------------------------------------------------
// Обновление данных и мониторинг
// ---------------------------------------------------------------------------

function updateUpdatedAt() {
  const el = $('footer-updated');
  if (el) el.textContent = `Обновлено: ${formatDateTime(new Date().toISOString())}`;
}

function setRefreshBusy(busy) {
  const btn = $('btn-refresh');
  if (!btn) return;
  btn.classList.toggle('is-loading', busy);
  btn.disabled = busy;
}

async function refreshAll({ manual = false } = {}) {
  if (state.refreshing) {
    state.pendingRefresh = true;
    return;
  }
  state.refreshing = true;
  if (manual) setRefreshBusy(true);
  try {
    const results = await Promise.allSettled([
      loadStatus(),
      loadPrinters(),
      loadDashboard(),
      loadJobsPage(state.jobs.offset),
    ]);
    const errors = results
      .filter((r) => r.status === 'rejected')
      .map((r) => r.reason?.message || 'неизвестная ошибка');
    showBanner(errors);
    if (manual && errors.length === 0) toast('Данные обновлены', 'ok');
    if (results.some((r) => r.status === 'fulfilled')) updateUpdatedAt();
  } catch (err) {
    showBanner([err.message]);
  } finally {
    state.refreshing = false;
    if (manual) setRefreshBusy(false);
    if (state.pendingRefresh) {
      state.pendingRefresh = false;
      scheduleRefresh(100);
    }
  }
}

async function loadStatus() {
  const st = await api.getStatus();
  if (st) renderStatus(st);
}

async function refreshStatus() {
  try {
    await loadStatus();
  } catch (err) {
    console.warn('[PrintStat] не удалось обновить статус:', err.message);
  }
}

// scheduleRefresh объединяет всплески push-событий в одно обновление.
// Если таймер уже запланирован, не откладываем его (throttle, а не debounce):
// иначе непрерывный поток заданий мог бы навсегда отложить обновление UI.
function scheduleRefresh(delay = 700) {
  if (state.timers.refresh) return;
  state.timers.refresh = setTimeout(() => {
    state.timers.refresh = null;
    refreshAll();
  }, delay);
}

async function onToggleMonitoring() {
  const btn = $('btn-toggle-monitoring');
  btn.disabled = true;
  try {
    const st = await api.toggleMonitoring();
    if (st) renderStatus(st);
    const active = Boolean(st?.monitoring);
    toast(active ? 'Мониторинг возобновлён' : 'Мониторинг поставлен на паузу', active ? 'ok' : 'warn');
  } catch (err) {
    toast(err.message, 'error');
    showBanner([err.message]);
    await refreshStatus();
  } finally {
    if (state.status) renderStatus(state.status);
    else btn.disabled = false;
  }
}

// ---------------------------------------------------------------------------
// События
// ---------------------------------------------------------------------------

function subscribeEvents() {
  onEvent('job:completed', () => scheduleRefresh(700));
  onEvent('printer:status_changed', () => scheduleRefresh(350));
  onEvent('status:changed', (payload) => {
    if (!payload || typeof payload !== 'object') return;
    const wasMonitoring = Boolean(state.status?.monitoring);
    renderStatus(payload);
    // Запуск/возобновление сбора (в т.ч. автоматический старт после OnStartup)
    // может принести новые данные — обновляем дашборд.
    if (payload.monitoring && !wasMonitoring) scheduleRefresh(400);
  });
}

function bindEvents() {
  $('btn-refresh')?.addEventListener('click', () => refreshAll({ manual: true }));
  $('btn-toggle-monitoring')?.addEventListener('click', onToggleMonitoring);
  $('btn-settings')?.addEventListener('click', openSettings);
  $('btn-settings-close')?.addEventListener('click', requestCloseSettings);
  $('btn-settings-cancel')?.addEventListener('click', requestCloseSettings);
  $('settings-form')?.addEventListener('submit', onSettingsSubmit);
  $('settings-modal')?.addEventListener('mousedown', (ev) => {
    if (ev.target === ev.currentTarget) requestCloseSettings();
  });
  $('btn-open-data')?.addEventListener('click', () =>
    openSettingsFolder(api.openDataDir, 'папку данных'));
  $('btn-open-config')?.addEventListener('click', () =>
    openSettingsFolder(api.openConfigDir, 'папку конфигурации'));
  $('btn-open-log')?.addEventListener('click', () =>
    openSettingsFolder(api.openLogDir, 'папку журналов'));
  document.addEventListener('keydown', (ev) => {
    if (!state.settingsOpen) return;
    if (ev.key === 'Escape') {
      ev.preventDefault();
      requestCloseSettings();
    } else if (ev.key === 'Tab') {
      trapSettingsFocus(ev);
    }
  });
  $('period-switch')?.addEventListener('click', (ev) => {
    const btn = ev.target.closest('button[data-days]');
    if (!btn) return;
    const days = clampPeriodDays(Number(btn.dataset.days));
    if (days === state.periodDays) return;
    state.periodDays = days;
    renderPeriodSwitch();
    loadDashboard()
      .then(() => showBanner([]))
      .catch((err) => showBanner([err.message]));
  });

  $('jobs-filters')?.addEventListener('submit', (ev) => {
    ev.preventDefault();
    onFiltersSubmit();
  });
  $('btn-reset-filters')?.addEventListener('click', onFiltersReset);
  $('filter-search')?.addEventListener('input', () => {
    clearTimeout(state.timers.search);
    state.timers.search = setTimeout(async () => {
      readFilters();
      try {
        await loadJobsPage(0);
        showBanner([]);
      } catch (err) {
        toast(err.message, 'error');
        showBanner([err.message]);
      }
    }, 350);
  });
  $('filter-printer')?.addEventListener('change', onFiltersSubmit);
  $('filter-status')?.addEventListener('change', onFiltersSubmit);
  $('jobs-prev')?.addEventListener('click', () => loadJobsPage(Math.max(0, state.jobs.offset - state.jobs.limit)).catch((err) => toast(err.message, 'error')));
  $('jobs-next')?.addEventListener('click', () => loadJobsPage(state.jobs.offset + state.jobs.limit).catch((err) => toast(err.message, 'error')));
  $('btn-export')?.addEventListener('click', onExportCSV);

  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) refreshStatus();
  });
}

async function init() {
  state.charts = createCharts();
  bindEvents();

  if (!bindingsReady()) {
    setBadge($('badge-monitoring'), 'danger', 'Нет связи с приложением');
    setBadge($('badge-db'), 'muted', 'БД: —');
    showBanner(['Wails-биндинги недоступны. Откройте PrintStat как настольное приложение (не в обычном браузере).']);
    return;
  }

  try {
    const info = await api.getAppInfo();
    if (info) applyInfo(info);
  } catch (err) {
    showBanner([`Не удалось получить сведения о приложении: ${err.message}`]);
  }

  subscribeEvents();
  await refreshAll();

  state.timers.status = setInterval(refreshStatus, 15000);
  state.timers.auto = setInterval(() => {
    if (!document.hidden) refreshAll();
  }, 60000);
}

init().catch((err) => {
  console.error('[PrintStat] ошибка инициализации:', err);
  showBanner([`Ошибка инициализации интерфейса: ${err?.message || err}`]);
});
