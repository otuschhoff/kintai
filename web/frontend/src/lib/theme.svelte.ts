export type ThemePreference = 'system' | 'dark' | 'light';
export type ResolvedTheme = 'dark' | 'light';

const STORAGE_KEY = 'kintai.theme';

function readStoredPreference(): ThemePreference {
  if (typeof localStorage === 'undefined') return 'system';
  const raw = localStorage.getItem(STORAGE_KEY);
  if (raw === 'dark' || raw === 'light' || raw === 'system') return raw;
  return 'system';
}

function resolveTheme(pref: ThemePreference): ResolvedTheme {
  if (pref === 'dark' || pref === 'light') return pref;
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    return window.matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
  }
  return 'dark';
}

function applyThemeToDOM(resolved: ResolvedTheme): void {
  if (typeof document !== 'undefined') {
    document.documentElement.dataset.theme = resolved;
  }
}

class ThemeStore {
  preference = $state<ThemePreference>(readStoredPreference());
  resolved = $derived<ResolvedTheme>(resolveTheme(this.preference));

  constructor() {
    applyThemeToDOM(this.resolved);
  }

  set(pref: ThemePreference): void {
    this.preference = pref;
    if (typeof localStorage !== 'undefined') {
      localStorage.setItem(STORAGE_KEY, pref);
    }
    applyThemeToDOM(resolveTheme(pref));
  }

  cycle(): void {
    const order: ThemePreference[] = ['dark', 'light', 'system'];
    const idx = order.indexOf(this.preference);
    this.set(order[(idx + 1) % order.length]);
  }
}

export const themeStore = new ThemeStore();
