import { describe, expect, it } from 'vitest';
import { formatMinutes } from './types';
import { detectBrowserLocale, i18n } from './i18n.svelte';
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
  it('detects browser locale from priority list with fallback to en', () => {
    expect(detectBrowserLocale(['fr-FR', 'de-AT', 'en-US'])).toBe('de');
    expect(detectBrowserLocale(['ja-JP', 'en-GB', 'de-DE'])).toBe('en');
    expect(detectBrowserLocale(['es-ES', 'fr-FR'])).toBe('en');
  });

  it('switches between EN, DE, and Auto override modes and syncs document lang', () => {
    i18n.set('de');
    expect(i18n.preference).toBe('de');
    expect(i18n.locale).toBe('de');
    expect(i18n.t('nav.timesheet')).toBe('Monatsnachweis');
    expect(document.documentElement.lang).toBe('de');

    i18n.set('en');
    expect(i18n.preference).toBe('en');
    expect(i18n.t('nav.timesheet')).toBe('Timesheet');
    expect(document.documentElement.lang).toBe('en');

    i18n.set('auto');
    expect(i18n.preference).toBe('auto');
    expect(i18n.locale).toBe(i18n.detected);
    expect(document.documentElement.lang).toBe(i18n.detected);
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
