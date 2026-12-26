// Обёртка над Wails-биндингами (window.go.app.Bindings.*) и событиями.
// Если приложение открыто вне Wails, методы возвращают понятную ошибку.

const NAMESPACE = 'app';
const STRUCT = 'Bindings';

function bindings() {
  const ns = globalThis.window?.go?.[NAMESPACE];
  return ns?.[STRUCT] ?? null;
}

export function bindingsReady() {
  return typeof bindings()?.GetAppInfo === 'function';
}

async function invoke(method, ...args) {
  const target = bindings();
  const fn = target?.[method];
  if (typeof fn !== 'function') {
    throw new Error(`Wails-биндинг ${NAMESPACE}.${STRUCT}.${method} недоступен`);
  }
  try {
    return await fn(...args);
  } catch (err) {
    throw new Error(normalizeError(err));
  }
}

function normalizeError(err) {
  if (typeof err === 'string') return err;
  if (err && typeof err.message === 'string') return err.message;
  try {
    return JSON.stringify(err);
  } catch {
    return String(err);
  }
}

export const api = {
  getAppInfo: () => invoke('GetAppInfo'),
  getStatus: () => invoke('GetStatus'),
  getPrinters: () => invoke('GetPrinters'),
  getOverviewKPI: () => invoke('GetOverviewKPI'),
  getDailyStats: (from, to, printerId = 0) => invoke('GetDailyStats', from, to, printerId),
  getHourlyStats: (hours = 24, printerId = 0) => invoke('GetHourlyStats', hours, printerId),
  getTopUsers: (limit, from, to) => invoke('GetTopUsers', limit, from, to),
  getTopPrinters: (limit, from, to) => invoke('GetTopPrinters', limit, from, to),
  getJobs: (filter) => invoke('GetJobs', filter),
  exportJobsCSV: (filter) => invoke('ExportJobsCSV', filter),
  pauseMonitoring: () => invoke('PauseMonitoring'),
  resumeMonitoring: () => invoke('ResumeMonitoring'),
  toggleMonitoring: () => invoke('ToggleMonitoring'),
  enableEventLog: () => invoke('EnableEventLog'),
  getSettings: () => invoke('GetSettings'),
  saveSettings: (update) => invoke('SaveSettings', update),
  openDataDir: () => invoke('OpenDataDir'),
  openConfigDir: () => invoke('OpenConfigDir'),
  openLogDir: () => invoke('OpenLogDir'),
};

// onEvent подписывается на push-событие Wails; возвращает функцию отписки.
export function onEvent(name, handler) {
  const runtime = globalThis.window?.runtime;
  if (typeof runtime?.EventsOn !== 'function') return () => {};
  let active = true;
  const wrapped = (...args) => {
    if (!active) return;
    try {
      handler(...args);
    } catch (err) {
      console.error(`[PrintStat] ошибка обработчика события ${name}:`, err);
    }
  };
  const off = runtime.EventsOn(name, wrapped);
  let unsubscribed = false;
  return () => {
    active = false;
    if (unsubscribed) return;
    unsubscribed = true;
    if (typeof off === 'function') {
      try {
        off();
      } catch {
        /* ignore */
      }
    }
  };
}
