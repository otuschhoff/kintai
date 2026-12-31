export type Locale = 'en' | 'de';
export type LocalePreference = 'auto' | Locale;

const STORAGE_KEY = 'kintai.locale';

const MESSAGES: Record<Locale, Record<string, string>> = {
  en: {
    'app.title': 'kintai',
    'app.subtitle': 'Time & Leave Management',
    'nav.dashboard': 'Dashboard',
    'nav.clock': 'Clock In / Out',
    'nav.timesheet': 'Timesheet',
    'nav.requests': 'Requests',
    'nav.presence': 'Presence Board',
    'nav.reports': 'Reports',
    'nav.hradmin': 'HR Admin',
    'nav.archive': 'Migration & Archive',
    'nav.settings': 'Settings',
    'settings.title': 'Settings',
    'settings.subtitle': 'Operational safety controls, language, display preferences, and runtime session details.',
    'settings.read_only_title': 'Read-Only Mode',
    'settings.read_only_active': 'READ-ONLY ACTIVE',
    'settings.writes_enabled': 'WRITES ENABLED',
    'settings.read_only_desc': 'When enabled, all modifying API requests (clocking, absence requests, approvals, and HR edits) are blocked server-side with HTTP 503.',
    'settings.admin_only': 'Only users with the admin role can change this setting.',
    'settings.enable_read_only': 'Enable Read-Only',
    'settings.disable_read_only': 'Disable Read-Only',
    'settings.language_title': 'Interface Language',
    'settings.language_desc': 'Automatically follows browser language, or select an explicit override.',
    'settings.appearance_title': 'Appearance',
    'settings.appearance_desc': 'Switch between Dark, Light, and System color themes.',
    'settings.runtime_title': 'Runtime & Session',
    'action.search': 'Quick Jump (Ctrl+K)',
    'action.export_csv': 'Export CSV',
    'action.export_xlsx': 'Export Excel',
    'action.clock_in': 'Clock In',
    'action.clock_out': 'Clock Out',
    'action.mobile_work': 'Mobile Working',
    'action.home_office': 'Home Office',
    'action.submit': 'Submit',
    'action.logout': 'Sign Out',
    'label.status': 'Status',
    'label.flextime': 'Flextime Balance',
    'label.vacation_remaining': 'Vacation Remaining',
    'label.elapsed_today': 'Elapsed Today',
    'label.negative_leave_warn': 'Warning: remaining vacation balance is negative.',
    'label.read_only': 'Read-only maintenance drain active',
    'label.live': 'Live',
    'label.offline': 'Offline'
  },
  de: {
    'app.title': 'kintai',
    'app.subtitle': 'Zeit- & Urlaubsverwaltung',
    'nav.dashboard': 'Uebersicht',
    'nav.clock': 'Stempeln',
    'nav.timesheet': 'Monatsnachweis',
    'nav.requests': 'Antraege',
    'nav.presence': 'Anwesenheit',
    'nav.reports': 'Berichte',
    'nav.hradmin': 'HR-Verwaltung',
    'nav.archive': 'Migration & Archiv',
    'nav.settings': 'Einstellungen',
    'settings.title': 'Einstellungen',
    'settings.subtitle': 'Betriebssicherheit, Sprache, Darstellung und Laufzeitinformationen.',
    'settings.read_only_title': 'Schreibschutzmodus',
    'settings.read_only_active': 'SCHREIBSCHUTZ AKTIV',
    'settings.writes_enabled': 'SCHREIBZUGRIFF AKTIV',
    'settings.read_only_desc': 'Wenn aktiviert, werden alle aendernden API-Anfragen (Stempeln, Antraege, Freigaben und HR-Aenderungen) serverseitig mit HTTP 503 blockiert.',
    'settings.admin_only': 'Nur Benutzer mit der Rolle admin koennen diese Einstellung aendern.',
    'settings.enable_read_only': 'Schreibschutz aktivieren',
    'settings.disable_read_only': 'Schreibschutz deaktivieren',
    'settings.language_title': 'Oberflaechensprache',
    'settings.language_desc': 'Erkennt automatisch die Browsersprache oder erlaubt eine manuelle Auswahl.',
    'settings.appearance_title': 'Erscheinungsbild',
    'settings.appearance_desc': 'Zwischen Dunkel-, Hell- und Systemfarbschema wechseln.',
    'settings.runtime_title': 'Laufzeit & Sitzung',
    'action.search': 'Schnellsuche (Strg+K)',
    'action.export_csv': 'CSV-Export',
    'action.export_xlsx': 'Excel-Export',
    'action.clock_in': 'Kommen',
    'action.clock_out': 'Gehen',
    'action.mobile_work': 'Mobiles Arbeiten',
    'action.home_office': 'Homeoffice',
    'action.submit': 'Absenden',
    'action.logout': 'Abmelden',
    'label.status': 'Status',
    'label.flextime': 'Gleitzeitsaldo',
    'label.vacation_remaining': 'Resturlaub',
    'label.elapsed_today': 'Heute gearbeitet',
    'label.negative_leave_warn': 'Hinweis: Der Resturlaub ist im Minus.',
    'label.read_only': 'Nur-Lese-Wartungsmodus aktiv',
    'label.live': 'Verbunden',
    'label.offline': 'Getrennt'
  }
};

function parseLocaleTag(raw: string | null | undefined): Locale | null {
  if (!raw) return null;
  const s = raw.trim().toLowerCase();
  if (s === 'de' || s.startsWith('de-') || s.startsWith('de_')) return 'de';
  if (s === 'en' || s.startsWith('en-') || s.startsWith('en_')) return 'en';
  return null;
}

export function detectBrowserLocale(languages?: readonly string[]): Locale {
  const candidates: string[] = [];
  if (languages && languages.length > 0) {
    candidates.push(...languages);
  } else if (typeof navigator !== 'undefined') {
    if (Array.isArray(navigator.languages) && navigator.languages.length > 0) {
      candidates.push(...navigator.languages);
    }
    if (navigator.language) {
      candidates.push(navigator.language);
    }
  }
  for (const tag of candidates) {
    const matched = parseLocaleTag(tag);
    if (matched) return matched;
  }
  return 'en';
}

function readInitialPreference(): LocalePreference {
  if (typeof window !== 'undefined' && window.location?.search) {
    const params = new URLSearchParams(window.location.search);
    const param = (params.get('lang') ?? params.get('locale') ?? '').trim().toLowerCase();
    if (param === 'auto') return 'auto';
    const parsed = parseLocaleTag(param);
    if (parsed) return parsed;
  }
  if (typeof localStorage !== 'undefined') {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (raw === 'auto' || raw === 'en' || raw === 'de') return raw;
  }
  return 'auto';
}

class I18nStore {
  preference = $state<LocalePreference>(readInitialPreference());
  detected = $state<Locale>(detectBrowserLocale());

  constructor() {
    this.syncDocumentLang();
    if (typeof window !== 'undefined') {
      window.addEventListener('languagechange', () => {
        this.detected = detectBrowserLocale();
        this.syncDocumentLang();
      });
    }
  }

  get locale(): Locale {
    return this.preference === 'auto' ? this.detected : this.preference;
  }

  t(key: string): string {
    return MESSAGES[this.locale][key] ?? MESSAGES.en[key] ?? key;
  }

  toggle(): void {
    this.set(this.locale === 'en' ? 'de' : 'en');
  }

  set(pref: LocalePreference): void {
    this.preference = pref;
    if (pref === 'auto') {
      this.detected = detectBrowserLocale();
    }
    if (typeof localStorage !== 'undefined') {
      if (pref === 'auto') {
        localStorage.removeItem(STORAGE_KEY);
      } else {
        localStorage.setItem(STORAGE_KEY, pref);
      }
    }
    this.syncDocumentLang();
  }

  private syncDocumentLang(): void {
    if (typeof document !== 'undefined') {
      document.documentElement.lang = this.locale;
    }
  }
}

export const i18n = new I18nStore();
