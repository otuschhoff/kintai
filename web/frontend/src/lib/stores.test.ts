import { describe, expect, it } from 'vitest';
import { formatMinutes } from './types';
import { i18n } from './i18n.svelte';
import { themeStore } from './theme.svelte';

describe('formatMinutes', () => {
  it('formats zero, positive, signed, and negative durations', () => {
    expect(formatMinutes(0)).toBe('00:00');
    expect(formatMinutes(510)).toBe('08:30');
    expect(formatMinutes(75, true)).toBe('+01:15');
    expect(formatMinutes(-135, true)).toBe('-02:15');
  });
});

describe('i18n store', () => {
  it('switches between EN and DE catalogs', () => {
    i18n.set('en');
    expect(i18n.t('nav.timesheet')).toBe('Timesheet');
    i18n.set('de');
    expect(i18n.t('nav.timesheet')).toBe('Monatsnachweis');
    i18n.set('en');
  });
});

describe('theme store', () => {
  it('sets data-theme on documentElement for dark and light modes', () => {
    themeStore.set('light');
    expect(document.documentElement.dataset.theme).toBe('light');
    themeStore.set('dark');
    expect(document.documentElement.dataset.theme).toBe('dark');
  });
});
