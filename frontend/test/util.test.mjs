import test from 'node:test';
import assert from 'node:assert/strict';

import {
  addDays,
  buildJobFilter,
  buildSettingsUpdate,
  clampPeriodDays,
  describeDBTarget,
  esc,
  formatBytes,
  formatDuration,
  formatNumber,
  jobStatusLabel,
  parseDateInput,
  periodOptions,
  periodRange,
  printerStatusLabel,
  startOfLocalDay,
  toDateInput,
  tonerClass,
  tonerWidth,
} from '../src/util.js';

test('formatNumber и formatBytes', () => {
  assert.equal(formatNumber(1234567), '1\u00a0234\u00a0567');
  assert.equal(formatNumber('bad'), '0');
  assert.equal(formatBytes(0), '0 Б');
  assert.equal(formatBytes(-5), '0 Б');
  assert.equal(formatBytes(900), '900 Б');
  assert.equal(formatBytes(1536), '1,5 КБ');
  assert.equal(formatBytes(15 * 1024 * 1024), '15 МБ');
  assert.match(formatBytes(5 * 1024 ** 4), /5 ТБ$/);
});

test('formatDuration', () => {
  assert.equal(formatDuration(null), '—');
  assert.equal(formatDuration(0), '0 мс');
  assert.equal(formatDuration(250), '250 мс');
  assert.equal(formatDuration(1500), '1,5 с');
  assert.equal(formatDuration(60000), '1 мин');
  assert.equal(formatDuration(125000), '2 мин 5 с');
});

test('локальные даты и periodRange', () => {
  const now = new Date(2026, 11, 26, 15, 30, 0); // 26.12.2026 15:30 локально
  const range = periodRange(7, now);
  assert.equal(range.days, 7);
  assert.equal(range.fromInput, '2026-12-20');
  assert.equal(range.toInput, '2026-12-26');
  assert.equal(toDateInput(range.fromDate), '2026-12-20');
  assert.equal(range.fromIso, new Date(2026, 11, 20, 0, 0, 0).toISOString());
  assert.equal(range.toIso, new Date(2026, 11, 27, 0, 0, 0).toISOString());
  assert.equal(toDateInput(addDays(startOfLocalDay(now), -1)), '2026-12-25');
  assert.equal(clampPeriodDays(0), 1);
  assert.equal(clampPeriodDays(1000), 366);
  assert.equal(clampPeriodDays('abc'), 30);
  assert.deepEqual(periodOptions(30), [7, 14, 30, 90]);
  assert.deepEqual(periodOptions(10), [7, 10, 14, 30, 90]);
});

test('parseDateInput отвергает несуществующие даты', () => {
  const d = parseDateInput('2026-02-28');
  assert.ok(d);
  assert.equal(d.getFullYear(), 2026);
  assert.equal(d.getMonth(), 1);
  assert.equal(d.getDate(), 28);
  assert.equal(parseDateInput('2026-02-30'), null);
  assert.equal(parseDateInput('26.12.2026'), null);
  assert.equal(parseDateInput(''), null);
});

test('buildJobFilter формирует snake_case DTO и полуоткрытый диапазон дат', () => {
  const filter = buildJobFilter({
    search: '  report ',
    printerId: '3',
    status: 'Completed',
    from: '2026-12-01',
    to: '2026-12-26',
    limit: 50,
    offset: 100,
  });
  assert.deepEqual(filter, {
    printer_id: 3,
    user_name: '',
    search: 'report',
    status: 'Completed',
    from: new Date(2026, 11, 1, 0, 0, 0).toISOString(),
    to: new Date(2026, 11, 27, 0, 0, 0).toISOString(),
    limit: 50,
    offset: 100,
  });
  const empty = buildJobFilter({});
  assert.equal(empty.printer_id, 0);
  assert.equal(empty.from, '');
  assert.equal(empty.to, '');
  assert.equal(empty.limit, 0);
  assert.equal(empty.offset, 0);
});

test('buildSettingsUpdate и describeDBTarget', () => {
  assert.deepEqual(buildSettingsUpdate({}), {
    autostart: false,
    tray_enabled: false,
    start_minimized: false,
    close_to_tray: false,
    notifications_enabled: false,
    collector_auto_start: false,
  });
  assert.deepEqual(
    buildSettingsUpdate({
      autostart: 1,
      trayEnabled: true,
      startMinimized: 'yes',
      closeToTray: true,
      notificationsEnabled: false,
      collectorAutoStart: true,
    }),
    {
      autostart: true,
      tray_enabled: true,
      start_minimized: true,
      close_to_tray: true,
      notifications_enabled: false,
      collector_auto_start: true,
    },
  );
  assert.equal(
    describeDBTarget({ db_driver: 'sqlite', db_target: 'C:\\Data\\printstat.db' }),
    'SQLite · C:\\Data\\printstat.db',
  );
  assert.equal(
    describeDBTarget({ db_driver: 'postgres', db_target: '127.0.0.1:5432/printstat' }),
    'PostgreSQL · 127.0.0.1:5432/printstat',
  );
  assert.equal(describeDBTarget({ db_driver: 'sqlite', db_target: '' }), 'SQLite');
  assert.equal(describeDBTarget({}), '—');
});

test('статусы, тонер и экранирование', () => {
  assert.equal(printerStatusLabel('PaperJam'), 'Засор бумаги');
  assert.equal(printerStatusLabel('Custom'), 'Custom');
  assert.equal(jobStatusLabel('Failed'), 'Ошибка');
  assert.equal(tonerClass(null), 'muted');
  assert.equal(tonerClass(5), 'danger');
  assert.equal(tonerClass(20), 'warn');
  assert.equal(tonerClass(80), 'ok');
  assert.equal(tonerWidth(150), 100);
  assert.equal(tonerWidth(-10), 0);
  assert.equal(esc('<img src=x onerror="alert(1)">'), '&lt;img src=x onerror=&quot;alert(1)&quot;&gt;');
  assert.equal(esc(null), '');
});
