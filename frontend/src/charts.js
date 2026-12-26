// ECharts-графики дашборда PrintStat. Все инстансы создаются один раз и
// обновляются через setOption с notMerge, чтобы не накапливать серии.

import { t } from './i18n.js';
import { esc, formatChartDate, formatNumber } from './util.js';

const COLORS = {
  bw: '#60a5fa',
  color: '#f59e0b',
  hourly: '#2563eb',
  users: '#6366f1',
  printers: '#0ea5e9',
  errors: '#ef4444',
  axis: '#94a3b8',
  grid: '#eef2f7',
  text: '#475569',
};

const BASE_TEXT = {
  fontFamily: '"Segoe UI", system-ui, -apple-system, Roboto, Arial, sans-serif',
  color: COLORS.text,
  fontSize: 12,
};

function tooltipBase() {
  return {
    trigger: 'axis',
    confine: true,
    backgroundColor: 'rgba(15, 23, 42, 0.94)',
    borderWidth: 0,
    padding: [8, 12],
    textStyle: { color: '#f8fafc', fontSize: 12.5 },
    axisPointer: { type: 'shadow', shadowStyle: { color: 'rgba(148, 163, 184, 0.14)' } },
  };
}

function valueAxis(extra = {}) {
  return {
    type: 'value',
    minInterval: 1,
    axisLabel: { color: COLORS.axis, fontSize: 11 },
    splitLine: { lineStyle: { color: COLORS.grid } },
    axisLine: { show: false },
    axisTick: { show: false },
    ...extra,
  };
}

function categoryAxis(data, extra = {}) {
  return {
    type: 'category',
    data,
    axisLine: { lineStyle: { color: '#cbd5e1' } },
    axisTick: { show: false },
    axisLabel: { color: COLORS.axis, fontSize: 11, hideOverlap: true },
    ...extra,
  };
}

function dailyOption(rows) {
  const dates = rows.map((r) => formatChartDate(r.date));
  const bw = rows.map((r) => Number(r.bw_pages) || 0);
  const color = rows.map((r) => Number(r.color_pages) || 0);
  const jobs = rows.map((r) => Number(r.jobs_count) || 0);
  return {
    textStyle: BASE_TEXT,
    animationDuration: 450,
    grid: { left: 8, right: 14, top: 48, bottom: 4, containLabel: true },
    legend: {
      top: 0,
      right: 0,
      icon: 'roundRect',
      itemWidth: 10,
      itemHeight: 10,
      itemGap: 16,
      textStyle: { color: COLORS.text, fontSize: 12 },
    },
    tooltip: {
      ...tooltipBase(),
      formatter(params) {
        const list = Array.isArray(params) ? params : [params];
        const idx = list[0]?.dataIndex ?? 0;
        const title = rows[idx]?.date ? formatChartDate(rows[idx].date) : String(list[0]?.axisValue ?? '');
        const lines = list.map(
          (p) => `<div style="display:flex;justify-content:space-between;gap:18px"><span>${p.marker}${esc(p.seriesName)}</span><b>${formatNumber(p.value)}</b></div>`,
        );
        return [
          `<div style="margin-bottom:5px;font-weight:600">${esc(title)}</div>`,
          ...lines,
          `<div style="margin-top:5px;opacity:.75">${esc(t('charts.jobs', { value: formatNumber(jobs[idx] ?? 0) }))}</div>`,
        ].join('');
      },
    },
    xAxis: categoryAxis(dates, { boundaryGap: true }),
    yAxis: valueAxis(),
    series: [
      {
        name: t('charts.bw'),
        type: 'bar',
        stack: 'pages',
        barMaxWidth: 26,
        data: bw,
        itemStyle: { color: COLORS.bw },
        emphasis: { focus: 'series' },
      },
      {
        name: t('charts.color'),
        type: 'bar',
        stack: 'pages',
        barMaxWidth: 26,
        data: color,
        itemStyle: { color: COLORS.color, borderRadius: [5, 5, 0, 0] },
        emphasis: { focus: 'series' },
      },
    ],
  };
}

function hourlyOption(rows) {
  const hours = rows.map((r) => `${String(Number(r.hour) || 0).padStart(2, '0')}:00`);
  const totals = rows.map((r) => Number(r.total_pages) || 0);
  const jobs = rows.map((r) => Number(r.jobs_count) || 0);
  const colors = rows.map((r) => Number(r.color_pages) || 0);
  return {
    textStyle: BASE_TEXT,
    animationDuration: 450,
    grid: { left: 8, right: 14, top: 22, bottom: 4, containLabel: true },
    tooltip: {
      ...tooltipBase(),
      axisPointer: { type: 'line', lineStyle: { color: 'rgba(37, 99, 235, 0.35)' } },
      formatter(params) {
        const list = Array.isArray(params) ? params : [params];
        const idx = list[0]?.dataIndex ?? 0;
        const hour = String(rows[idx]?.hour ?? 0).padStart(2, '0');
        return [
          `<div style="margin-bottom:5px;font-weight:600">${esc(hour)}:00–${esc(hour)}:59</div>`,
          `<div style="display:flex;justify-content:space-between;gap:18px"><span>${esc(t('charts.totalPages'))}</span><b>${formatNumber(totals[idx] ?? 0)}</b></div>`,
          `<div style="display:flex;justify-content:space-between;gap:18px"><span>${esc(t('charts.colorPages'))}</span><b>${formatNumber(colors[idx] ?? 0)}</b></div>`,
          `<div style="display:flex;justify-content:space-between;gap:18px"><span>${esc(t('charts.jobsShort'))}</span><b>${formatNumber(jobs[idx] ?? 0)}</b></div>`,
        ].join('');
      },
    },
    xAxis: categoryAxis(hours, {
      boundaryGap: false,
      axisLabel: { color: COLORS.axis, fontSize: 10.5, interval: 2, hideOverlap: true },
    }),
    yAxis: valueAxis(),
    series: [
      {
        name: t('charts.pages'),
        type: 'line',
        smooth: 0.35,
        symbol: 'circle',
        symbolSize: 5,
        showSymbol: false,
        lineStyle: { color: COLORS.hourly, width: 2.5 },
        itemStyle: { color: COLORS.hourly },
        areaStyle: {
          color: {
            type: 'linear',
            x: 0,
            y: 0,
            x2: 0,
            y2: 1,
            colorStops: [
              { offset: 0, color: 'rgba(37, 99, 235, 0.30)' },
              { offset: 1, color: 'rgba(37, 99, 235, 0.02)' },
            ],
          },
        },
        data: totals,
      },
    ],
  };
}

function colorOption(bw, color) {
  return {
    textStyle: BASE_TEXT,
    animationDuration: 450,
    tooltip: {
      ...tooltipBase(),
      trigger: 'item',
      axisPointer: undefined,
      formatter(p) {
        return [
          `<div style="margin-bottom:4px;font-weight:600">${p.marker}${esc(p.name)}</div>`,
          `<div>${esc(t('charts.pagesColorTooltip', { pages: formatNumber(p.value), percent: String(p.percent ?? 0) }))}</div>`,
        ].join('');
      },
    },
    legend: {
      bottom: 0,
      left: 'center',
      icon: 'circle',
      itemWidth: 9,
      itemHeight: 9,
      itemGap: 20,
      textStyle: { color: COLORS.text, fontSize: 12 },
    },
    series: [
      {
        name: t('charts.pieSeries'),
        type: 'pie',
        radius: ['56%', '76%'],
        center: ['50%', '46%'],
        avoidLabelOverlap: true,
        padAngle: 2,
        itemStyle: { borderRadius: 6, borderColor: '#ffffff', borderWidth: 2 },
        label: { show: false },
        labelLine: { show: false },
        emphasis: { scale: true, scaleSize: 5 },
        data: [
          { name: t('charts.bw'), value: bw, itemStyle: { color: COLORS.bw } },
          { name: t('charts.color'), value: color, itemStyle: { color: COLORS.color } },
        ],
      },
    ],
  };
}

function topBarsOption(rows, { nameKey, color, barName }) {
  // Репозиторий отдаёт топ по убыванию; для горизонтальной диаграммы
  // разворачиваем, чтобы лидер оказался сверху.
  const reversed = [...rows].reverse();
  const names = reversed.map((r) => String(r[nameKey] ?? '—'));
  const pages = reversed.map((r) => Number(r.pages) || 0);
  const colorPages = reversed.map((r) => Number(r.color_pages) || 0);
  const jobs = reversed.map((r) => Number(r.jobs_count) || 0);
  // Оставляем справа место под подпись максимального столбца (formatNumber),
  // иначе значение у лидера обрезается краем графика.
  const maxPages = pages.reduce((m, v) => Math.max(m, v), 0);
  const labelSpace = maxPages > 0 ? Math.min(120, formatNumber(maxPages).length * 7 + 18) : 44;
  return {
    textStyle: BASE_TEXT,
    animationDuration: 450,
    grid: { left: 8, right: labelSpace, top: 6, bottom: 4, containLabel: true },
    tooltip: {
      ...tooltipBase(),
      formatter(params) {
        const list = Array.isArray(params) ? params : [params];
        const p = list[0];
        const idx = p?.dataIndex ?? 0;
        return [
          `<div style="margin-bottom:5px;font-weight:600">${esc(names[idx] ?? '')}</div>`,
          `<div style="display:flex;justify-content:space-between;gap:18px"><span>${esc(t('charts.pages'))}</span><b>${formatNumber(pages[idx] ?? 0)}</b></div>`,
          `<div style="display:flex;justify-content:space-between;gap:18px"><span>${esc(t('charts.colorPagesShort'))}</span><b>${formatNumber(colorPages[idx] ?? 0)}</b></div>`,
          `<div style="display:flex;justify-content:space-between;gap:18px"><span>${esc(t('charts.jobsShort'))}</span><b>${formatNumber(jobs[idx] ?? 0)}</b></div>`,
        ].join('');
      },
    },
    xAxis: valueAxis({ show: false }),
    yAxis: categoryAxis(names, {
      axisLine: { show: false },
      axisTick: { show: false },
      axisLabel: {
        color: '#334155',
        fontSize: 11.5,
        width: 150,
        overflow: 'truncate',
      },
    }),
    series: [
      {
        name: barName,
        type: 'bar',
        barMaxWidth: 18,
        data: pages,
        showBackground: true,
        backgroundStyle: { color: '#f1f5f9', borderRadius: 5 },
        itemStyle: {
          color: {
            type: 'linear',
            x: 0,
            y: 0,
            x2: 1,
            y2: 0,
            colorStops: [
              { offset: 0, color: `${color}b3` },
              { offset: 1, color },
            ],
          },
          borderRadius: [4, 6, 6, 4],
        },
        label: {
          show: true,
          position: 'right',
          color: COLORS.text,
          fontSize: 11,
          formatter: (p) => (Number(p.value) > 0 ? formatNumber(p.value) : ''),
        },
      },
    ],
  };
}

function errorsOption(rows) {
  const dates = rows.map((r) => formatChartDate(r.date));
  const errors = rows.map((r) => Number(r.errors_count) || 0);
  const jobs = rows.map((r) => Number(r.jobs_count) || 0);
  return {
    textStyle: BASE_TEXT,
    animationDuration: 450,
    grid: { left: 8, right: 14, top: 20, bottom: 4, containLabel: true },
    tooltip: {
      ...tooltipBase(),
      formatter(params) {
        const list = Array.isArray(params) ? params : [params];
        const idx = list[0]?.dataIndex ?? 0;
        const title = rows[idx]?.date ? formatChartDate(rows[idx].date) : String(list[0]?.axisValue ?? '');
        return [
          `<div style="margin-bottom:5px;font-weight:600">${esc(title)}</div>`,
          `<div style="display:flex;justify-content:space-between;gap:18px"><span>${esc(t('charts.errors'))}</span><b>${formatNumber(errors[idx] ?? 0)}</b></div>`,
          `<div style="display:flex;justify-content:space-between;gap:18px"><span>${esc(t('charts.allJobs'))}</span><b>${formatNumber(jobs[idx] ?? 0)}</b></div>`,
        ].join('');
      },
    },
    xAxis: categoryAxis(dates),
    yAxis: valueAxis(),
    series: [
      {
        name: t('charts.errors'),
        type: 'bar',
        barMaxWidth: 24,
        data: errors,
        itemStyle: { color: COLORS.errors, borderRadius: [5, 5, 0, 0] },
        emphasis: { itemStyle: { color: '#dc2626' } },
      },
    ],
  };
}

function setOverlay(chart, text) {
  const wrap = chart?.parentElement;
  if (!wrap) return;
  let overlay = wrap.querySelector('.chart-overlay');
  if (!text) {
    overlay?.remove();
    return;
  }
  if (!overlay) {
    overlay = document.createElement('div');
    overlay.className = 'chart-overlay';
    wrap.appendChild(overlay);
  }
  overlay.textContent = text;
}

function sum(rows, key) {
  return rows.reduce((acc, row) => acc + (Number(row?.[key]) || 0), 0);
}

// createCharts создаёт контроллер графиков. Если ECharts не загружен,
// возвращает no-op контроллер с сообщением в оверлеях.
export function createCharts(echartsLib = globalThis.echarts) {
  const defs = [
    ['daily', 'chart-daily'],
    ['hourly', 'chart-hourly'],
    ['color', 'chart-color'],
    ['topUsers', 'chart-top-users'],
    ['topPrinters', 'chart-top-printers'],
    ['errors', 'chart-errors'],
  ];

  const instances = {};
  const missingOverlays = [];
  for (const [key, id] of defs) {
    const el = document.getElementById(id);
    if (!el) continue;
    if (!echartsLib || typeof echartsLib.init !== 'function') {
      const wrap = el.parentElement;
      if (wrap) {
        const overlay = document.createElement('div');
        overlay.className = 'chart-overlay';
        overlay.textContent = t('charts.noLib');
        wrap.appendChild(overlay);
        missingOverlays.push(overlay);
      }
      continue;
    }
    instances[key] = echartsLib.init(el, null, { renderer: 'canvas' });
  }

  function apply(key, option, emptyText) {
    const chart = instances[key];
    if (!chart) return;
    setOverlay(chart, emptyText ?? null);
    if (emptyText) {
      chart.clear();
      return;
    }
    chart.setOption(option, { notMerge: true });
  }

  const listeners = [];
  if (echartsLib && typeof globalThis.ResizeObserver === 'function') {
    for (const chart of Object.values(instances)) {
      const observer = new ResizeObserver(() => {
        try {
          chart.resize();
        } catch {
          /* ignore */
        }
      });
      observer.observe(chart.getDom());
      listeners.push(observer);
    }
  }
  const onWindowResize = () => {
    for (const chart of Object.values(instances)) {
      try {
        chart.resize();
      } catch {
        /* ignore */
      }
    }
  };
  globalThis.addEventListener?.('resize', onWindowResize);

  const data = {
    daily: [],
    dailyLoaded: false,
    hourly: [],
    hourlyLoaded: false,
    color: [0, 0],
    colorLoaded: false,
    topUsers: [],
    topUsersLoaded: false,
    topPrinters: [],
    topPrintersLoaded: false,
    errors: [],
    errorsLoaded: false,
  };

  function renderDaily() {
    const rows = data.daily;
    const hasData = Array.isArray(rows) && rows.length > 0 && (sum(rows, 'bw_pages') + sum(rows, 'color_pages') > 0);
    apply('daily', dailyOption(rows || []), hasData ? null : t('charts.noPeriodData'));
  }

  function renderHourly() {
    const rows = data.hourly;
    const hasData = Array.isArray(rows) && rows.some((r) => (Number(r.jobs_count) || 0) > 0 || (Number(r.total_pages) || 0) > 0);
    apply('hourly', hourlyOption(rows || []), hasData ? null : t('charts.noHourly'));
  }

  function renderColor() {
    const [bw, color] = data.color;
    const total = (Number(bw) || 0) + (Number(color) || 0);
    apply('color', colorOption(Number(bw) || 0, Number(color) || 0), total > 0 ? null : t('charts.noPeriodData'));
  }

  function renderTopUsers() {
    const rows = data.topUsers;
    const hasData = Array.isArray(rows) && rows.some((r) => (Number(r.pages) || 0) > 0);
    apply(
      'topUsers',
      topBarsOption(rows || [], { nameKey: 'user_name', color: COLORS.users, barName: t('charts.pages') }),
      hasData ? null : t('charts.noPeriodData'),
    );
  }

  function renderTopPrinters() {
    const rows = data.topPrinters;
    const hasData = Array.isArray(rows) && rows.some((r) => (Number(r.pages) || 0) > 0);
    apply(
      'topPrinters',
      topBarsOption(rows || [], { nameKey: 'printer_name', color: COLORS.printers, barName: t('charts.pages') }),
      hasData ? null : t('charts.noPeriodData'),
    );
  }

  function renderErrors() {
    const list = Array.isArray(data.errors) ? data.errors : [];
    const hasErrors = sum(list, 'errors_count') > 0;
    apply('errors', errorsOption(list), hasErrors ? null : t('charts.noErrors'));
  }

  return {
    setDaily(rows) {
      data.daily = Array.isArray(rows) ? rows : [];
      data.dailyLoaded = true;
      renderDaily();
    },
    setHourly(rows) {
      data.hourly = Array.isArray(rows) ? rows : [];
      data.hourlyLoaded = true;
      renderHourly();
    },
    setColorTotals(bw, color) {
      data.color = [Number(bw) || 0, Number(color) || 0];
      data.colorLoaded = true;
      renderColor();
    },
    setTopUsers(rows) {
      data.topUsers = Array.isArray(rows) ? rows : [];
      data.topUsersLoaded = true;
      renderTopUsers();
    },
    setTopPrinters(rows) {
      data.topPrinters = Array.isArray(rows) ? rows : [];
      data.topPrintersLoaded = true;
      renderTopPrinters();
    },
    setErrors(rows) {
      data.errors = Array.isArray(rows) ? rows : [];
      data.errorsLoaded = true;
      renderErrors();
    },
    // relocalize перерисовывает графики и подписи после смены языка.
    relocalize() {
      for (const overlay of missingOverlays) overlay.textContent = t('charts.noLib');
      if (data.dailyLoaded) renderDaily();
      if (data.hourlyLoaded) renderHourly();
      if (data.colorLoaded) renderColor();
      if (data.topUsersLoaded) renderTopUsers();
      if (data.topPrintersLoaded) renderTopPrinters();
      if (data.errorsLoaded) renderErrors();
    },
    resizeAll: onWindowResize,
    dispose() {
      globalThis.removeEventListener?.('resize', onWindowResize);
      for (const observer of listeners) observer.disconnect();
      for (const chart of Object.values(instances)) {
        try {
          chart.dispose();
        } catch {
          /* ignore */
        }
      }
    },
  };
}
