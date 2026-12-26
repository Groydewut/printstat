import test from 'node:test';
import assert from 'node:assert/strict';

import { applyI18n, getLang, getLocale, setLang, t, toggleLang } from '../src/i18n.js';
import {
  formatBytes,
  formatDuration,
  jobStatusLabel,
  printerStatusLabel,
} from '../src/util.js';

test('i18n: русский по умолчанию и подстановка параметров', () => {
  setLang('ru');
  assert.equal(getLang(), 'ru');
  assert.equal(getLocale(), 'ru-RU');
  assert.equal(t('button.save'), 'Сохранить');
  assert.equal(t('badge.buffer', { n: '1 234' }), 'Буфер: 1 234');
  assert.equal(t('badge.buffer', {}), 'Буфер: {n}');
  assert.equal(t('missing.key'), 'missing.key');
});

test('i18n: переключение на английский меняет строки и форматтеры', () => {
  const store = new Map();
  const texts = [];
  const attrs = [];
  globalThis.window = {
    localStorage: {
      getItem: (k) => (store.has(k) ? store.get(k) : null),
      setItem: (k, v) => store.set(k, v),
    },
  };
  globalThis.document = {
    documentElement: { lang: 'ru' },
    querySelectorAll(selector) {
      const m = /^\[(data-i18n[a-z-]*)\]$/.exec(selector);
      if (!m) return [];
      if (m[1] === 'data-i18n') {
        return [{
          getAttribute: () => 'button.save',
          set textContent(v) { texts.push(v); },
        }];
      }
      if (m[1] === 'data-i18n-title') {
        return [{
          getAttribute: () => 'button.settings',
          setAttribute: (name, value) => attrs.push([name, value]),
        }];
      }
      return [];
    },
  };

  try {
    assert.equal(toggleLang(), 'en');
    assert.equal(getLang(), 'en');
    assert.equal(getLocale(), 'en-US');
    assert.equal(store.get('printstat.lang'), 'en');
    assert.equal(globalThis.document.documentElement.lang, 'en');
    assert.equal(t('button.save'), 'Save');
    assert.deepEqual(texts, ['Save']);
    assert.deepEqual(attrs, [['title', 'Settings']]);

    assert.equal(formatBytes(1536), '1.5 KB');
    assert.equal(formatBytes(0), '0 B');
    assert.equal(formatDuration(1500), '1.5 s');
    assert.equal(formatDuration(125000), '2 min 5 s');
    assert.equal(printerStatusLabel('PaperJam'), 'Paper jam');
    assert.equal(jobStatusLabel('Failed'), 'Failed');

    assert.equal(toggleLang(), 'ru');
    assert.equal(store.get('printstat.lang'), 'ru');
    assert.equal(formatBytes(1536), '1,5 КБ');
  } finally {
    setLang('ru');
    delete globalThis.window;
    delete globalThis.document;
  }
});

test('i18n: applyI18n обновляет placeholder и не падает без DOM', () => {
  setLang('ru');
  applyI18n(null);
  applyI18n({});
  let received = '';
  const root = {
    querySelectorAll(selector) {
      if (selector === '[data-i18n-placeholder]') {
        return [{
          getAttribute: () => 'jobs.searchPlaceholder',
          setAttribute: (name, value) => {
            received = `${name}=${value}`;
          },
        }];
      }
      return [];
    },
  };
  applyI18n(root);
  assert.equal(received, 'placeholder=Документ или пользователь');
});
