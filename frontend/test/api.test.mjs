import test from 'node:test';
import assert from 'node:assert/strict';

import { api, bindingsReady, onEvent } from '../src/api.js';

test('api проксирует вызовы в window.go.app.Bindings и нормализует ошибки', async () => {
  const calls = [];
  globalThis.window = {
    go: {
      app: {
        Bindings: {
          GetAppInfo: async () => ({ name: 'PrintStat' }),
          GetJobs: async (f) => {
            calls.push(['GetJobs', f]);
            return { items: [], total: 0 };
          },
          GetDailyStats: async (...args) => {
            calls.push(['GetDailyStats', ...args]);
            return [];
          },
          GetOverviewKPI: async () => {
            throw 'сервис недоступен';
          },
          GetPrinters: async () => {
            throw new Error('нет БД');
          },
          GetSettings: async () => ({ autostart: false, db_driver: 'sqlite' }),
          SaveSettings: async (update) => {
            calls.push(['SaveSettings', update]);
            return { ...update, restart_required: true };
          },
          OpenDataDir: async () => {
            calls.push(['OpenDataDir']);
          },
          OpenConfigDir: async () => {
            throw new Error('проводник недоступен');
          },
          OpenLogDir: async () => {
            calls.push(['OpenLogDir']);
          },
          EnableEventLog: async () => {
            calls.push(['EnableEventLog']);
          },
        },
      },
    },
  };

  assert.equal(bindingsReady(), true);
  assert.deepEqual(await api.getAppInfo(), { name: 'PrintStat' });

  const filter = { search: 'x', printer_id: 2 };
  assert.deepEqual(await api.getJobs(filter), { items: [], total: 0 });
  assert.deepEqual(calls[0], ['GetJobs', filter]);

  await api.getDailyStats('2026-12-20', '2026-12-26', 0);
  assert.deepEqual(calls[1], ['GetDailyStats', '2026-12-20', '2026-12-26', 0]);

  await assert.rejects(() => api.getOverviewKPI(), /сервис недоступен/);
  await assert.rejects(() => api.getPrinters(), /нет БД/);

  assert.deepEqual(await api.getSettings(), { autostart: false, db_driver: 'sqlite' });
  const update = {
    autostart: true,
    tray_enabled: true,
    start_minimized: false,
    close_to_tray: true,
    notifications_enabled: false,
    collector_auto_start: true,
  };
  const saved = await api.saveSettings(update);
  assert.equal(saved.restart_required, true);
  assert.deepEqual(calls[calls.length - 1], ['SaveSettings', update]);
  await api.openDataDir();
  assert.deepEqual(calls[calls.length - 1], ['OpenDataDir']);
  await api.openLogDir();
  assert.deepEqual(calls[calls.length - 1], ['OpenLogDir']);
  await assert.rejects(() => api.openConfigDir(), /проводник недоступен/);
  await api.enableEventLog();
  assert.deepEqual(calls[calls.length - 1], ['EnableEventLog']);
});

test('api без Wails возвращает понятную ошибку', async () => {
  delete globalThis.window;
  assert.equal(bindingsReady(), false);
  await assert.rejects(() => api.getStatus(), /Wails-биндинг app\.Bindings\.GetStatus недоступен/);
  await assert.rejects(() => api.toggleMonitoring(), /Wails-биндинг app\.Bindings\.ToggleMonitoring недоступен/);
  await assert.rejects(() => api.saveSettings({}), /Wails-биндинг app\.Bindings\.SaveSettings недоступен/);
  await assert.rejects(() => api.openDataDir(), /Wails-биндинг app\.Bindings\.OpenDataDir недоступен/);
  await assert.rejects(() => api.enableEventLog(), /Wails-биндинг app\.Bindings\.EnableEventLog недоступен/);
});

test('onEvent подписывается, отписывается идемпотентно и изолирует ошибки', () => {
  let registered;
  let offCalls = 0;
  let handler;
  globalThis.window = {
    runtime: {
      EventsOn(name, cb) {
        registered = name;
        handler = cb;
        return () => {
          offCalls += 1;
        };
      },
    },
  };

  let got = 0;
  const off = onEvent('job:completed', () => {
    got += 1;
  });
  assert.equal(registered, 'job:completed');
  handler({ id: 1 });
  assert.equal(got, 1);

  off();
  off();
  handler({ id: 2 });
  assert.equal(got, 1);
  assert.equal(offCalls, 1);

  // Ошибка в обработчике не должна всплывать в runtime.
  const errors = [];
  const origError = console.error;
  console.error = (...args) => errors.push(args);
  try {
    onEvent('printer:status_changed', () => {
      throw new Error('boom');
    });
    handler();
  } finally {
    console.error = origError;
  }
  assert.equal(errors.length, 1);
});

test('onEvent без runtime возвращает no-op отписку', () => {
  globalThis.window = {};
  const off = onEvent('x', () => {
    throw new Error('не должен вызываться');
  });
  assert.equal(typeof off, 'function');
  off();
});
