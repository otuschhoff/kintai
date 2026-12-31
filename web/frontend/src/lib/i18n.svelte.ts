export type Locale = 'en' | 'de';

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

function readStoredLocale(): Locale {
  if (typeof localStorage !== 'undefined') {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (raw === 'en' || raw === 'de') return raw;
  }
  if (typeof navigator !== 'undefined' && navigator.language?.toLowerCase().startsWith('de')) {
    return 'de';
  }
  return 'en';
}

class I18nStore {
  locale = $state<Locale>(readStoredLocale());

  t(key: string): string {
    return MESSAGES[this.locale][key] ?? MESSAGES.en[key] ?? key;
  }

  toggle(): void {
    this.set(this.locale === 'en' ? 'de' : 'en');
  }

  set(loc: Locale): void {
    this.locale = loc;
    if (typeof localStorage !== 'undefined') {
      localStorage.setItem(STORAGE_KEY, loc);
    }
    if (typeof document !== 'undefined') {
      document.documentElement.lang = loc;
    }
  }
}

export const i18n = new I18nStore();
