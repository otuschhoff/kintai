import type {
  DashboardResponse,
  EmployeeSummary,
  KeytabRotateResponse,
  MeResponse,
  MonthlyTimesheet,
  PresenceEntry,
  SettingsResponse
} from './types';

let csrfToken = '';

export function setCSRFToken(token: string): void {
  csrfToken = token;
}

export class APIError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

async function requestJSON<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers);
  if (init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  const method = (init.method ?? 'GET').toUpperCase();
  if (method !== 'GET' && method !== 'HEAD' && csrfToken) {
    headers.set('X-Kintai-CSRF', csrfToken);
  }
  const resp = await fetch(path, { ...init, headers, credentials: 'same-origin' });
  if (!resp.ok) {
    let msg = `HTTP ${resp.status}`;
    try {
      const errBody = (await resp.json()) as { error?: string };
      if (errBody.error) msg = errBody.error;
    } catch {
      // keep default HTTP status message
    }
    throw new APIError(resp.status, msg);
  }
  if (resp.status === 204) {
    return undefined as T;
  }
  return (await resp.json()) as T;
}

export const api = {
  async me(): Promise<MeResponse> {
    const res = await requestJSON<MeResponse>('/api/v1/me');
    setCSRFToken(res.csrf_token);
    return res;
  },
  logout(): Promise<void> {
    return requestJSON<void>('/auth/logout', { method: 'POST' });
  },
  dashboard(): Promise<DashboardResponse> {
    return requestJSON<DashboardResponse>('/api/v1/dashboard');
  },
  timesheet(year: number, month: number): Promise<MonthlyTimesheet> {
    return requestJSON<MonthlyTimesheet>(`/api/v1/timesheet/${year}/${month}`);
  },
  presence(): Promise<PresenceEntry[]> {
    return requestJSON<PresenceEntry[]>('/api/v1/presence');
  },
  clock(action: string, terminalID = 2305): Promise<unknown> {
    return requestJSON('/api/v1/clock', {
      method: 'POST',
      body: JSON.stringify({ action, terminal_id: terminalID })
    });
  },
  submitAbsence(payload: Record<string, unknown>): Promise<unknown> {
    return requestJSON('/api/v1/requests/absences', {
      method: 'POST',
      body: JSON.stringify(payload)
    });
  },
  archiveTables(): Promise<string[]> {
    return requestJSON<string[]>('/api/v1/admin/archive/tables');
  },
  settings(): Promise<SettingsResponse> {
    return requestJSON<SettingsResponse>('/api/v1/settings');
  },
  setReadOnly(readOnly: boolean): Promise<SettingsResponse> {
    return requestJSON<SettingsResponse>('/api/v1/settings/read-only', {
      method: 'PUT',
      body: JSON.stringify({ read_only: readOnly })
    });
  },
  rotateKeytab(): Promise<KeytabRotateResponse> {
    return requestJSON<KeytabRotateResponse>('/api/v1/settings/keytab-rotate', {
      method: 'POST'
    });
  },
  searchEmployees(query: string): Promise<EmployeeSummary[]> {
    const qs = new URLSearchParams({ active_only: 'true', limit: '25' });
    if (query.trim()) qs.set('q', query.trim());
    return requestJSON<EmployeeSummary[]>(`/api/v1/hr/employees?${qs.toString()}`);
  },
  async startImpersonation(companyID: number, employeeNo: number): Promise<MeResponse> {
    const res = await requestJSON<MeResponse>('/api/v1/admin/impersonate', {
      method: 'POST',
      body: JSON.stringify({ company_id: companyID, employee_no: employeeNo })
    });
    setCSRFToken(res.csrf_token);
    return res;
  },
  async stopImpersonation(): Promise<MeResponse> {
    const res = await requestJSON<MeResponse>('/api/v1/admin/impersonate', {
      method: 'DELETE'
    });
    setCSRFToken(res.csrf_token);
    return res;
  },
  async downloadExport(format: 'csv' | 'xlsx' | 'json', title: string, headers: string[], rows: string[][]): Promise<Blob> {
    const reqHeaders = new Headers({ 'Content-Type': 'application/json' });
    if (csrfToken) reqHeaders.set('X-Kintai-CSRF', csrfToken);
    const resp = await fetch('/api/v1/export', {
      method: 'POST',
      headers: reqHeaders,
      credentials: 'same-origin',
      body: JSON.stringify({ format, title, headers, rows })
    });
    if (!resp.ok) throw new APIError(resp.status, `Export failed (${resp.status})`);
    return resp.blob();
  },
  async downloadPDF(reportType: string, locale: string, data: Record<string, unknown>): Promise<Blob> {
    const reqHeaders = new Headers({ 'Content-Type': 'application/json' });
    if (csrfToken) reqHeaders.set('X-Kintai-CSRF', csrfToken);
    const resp = await fetch(`/api/v1/reports/pdf?locale=${encodeURIComponent(locale)}`, {
      method: 'POST',
      headers: reqHeaders,
      credentials: 'same-origin',
      body: JSON.stringify({ report_type: reportType, locale, data })
    });
    if (!resp.ok) throw new APIError(resp.status, `PDF render failed (${resp.status})`);
    return resp.blob();
  }
};
