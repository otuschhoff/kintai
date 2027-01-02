export type RoleName = 'none' | 'employee' | 'manager' | 'hr' | 'admin';

export interface EmployeeKey {
  company_id: number;
  employee_no: number;
}

export interface Identity {
  principal: string;
  display_name: string;
  email: string;
  role: number;
  company_id?: number;
  employee_no?: number;
  web_user_id?: number;
  provider: string;
}

export interface MeResponse {
  identity: Identity;
  csrf_token: string;
  role_name: RoleName;
  is_admin?: boolean;
  impersonating?: boolean;
  original_principal?: string;
  read_only: boolean;
}

export interface EmployeeSummary {
  key: EmployeeKey;
  first_name: string;
  last_name: string;
  email: string;
  department: string;
  active: boolean;
}

export interface BookingDay {
  employee: EmployeeKey;
  date: string;
  day_plan_id: number;
  target_minutes: number;
  actual_minutes: number;
  break_minutes: number;
  balance_minutes: number;
  uncredited_minutes: number;
  error_code: number;
  calendar_code_1: string;
  calendar_code_2: string;
}

export interface VacationBalance {
  employee: EmployeeKey;
  year: number;
  carry_over: string;
  base_entitlement: string;
  adjustments: string;
  annual_entitlement: string;
  expired: string;
  taken: string;
  planned: string;
  remaining: string;
}

export interface DashboardResponse {
  unbound?: boolean;
  principal?: string;
  role_name?: string;
  employee?: {
    key: EmployeeKey;
    first_name: string;
    last_name: string;
    department: string;
  };
  date?: string;
  status?: string;
  live_elapsed_minutes?: number;
  today?: BookingDay;
  flextime_total_minutes?: number;
  vacation?: VacationBalance;
  negative_leave_warning?: boolean;
}

export interface MonthlyTimesheet {
  employee: EmployeeKey;
  year: number;
  month: number;
  days: BookingDay[];
  total_target_minutes: number;
  total_actual_minutes: number;
  total_break_minutes: number;
  total_balance_minutes: number;
  error_days: number;
}

export interface PresenceEntry {
  employee: EmployeeKey;
  display_name: string;
  department: string;
  status: string;
  status_label: string;
  since_hhmm?: string;
  absent_until?: string;
  expected_return?: string;
  long_absence?: boolean;
}

export interface KeytabRotationStatus {
  enabled: boolean;
  background?: boolean;
  principal?: string;
  realm?: string;
  current_kvno?: number;
  interval?: string;
  key_timestamp?: string;
  last_rotated_at?: string;
  last_attempt_at?: string;
  next_rotation_at?: string;
  last_error?: string;
  additional_spns?: string[];
}

export interface KeytabRotateResponse {
  rotated: boolean;
  principal: string;
  realm: string;
  previous_kvno: number;
  new_kvno: number;
  rotated_at: string;
  kpasswd_server: string;
  reload_warning?: string;
  keytab_rotation?: KeytabRotationStatus;
}

export interface SettingsResponse {
  read_only: boolean;
  storage_mode: string;
  notify_mode: string;
  seki_bridge_enabled: boolean;
  keytab_rotation?: KeytabRotationStatus;
}

export type NavSection =
  | 'dashboard'
  | 'clock'
  | 'timesheet'
  | 'requests'
  | 'presence'
  | 'reports'
  | 'hradmin'
  | 'archive'
  | 'settings';

export function formatMinutes(mins: number, signed = false): string {
  const neg = mins < 0;
  const abs = Math.abs(Math.trunc(mins));
  const h = Math.floor(abs / 60);
  const m = abs % 60;
  const body = `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}`;
  if (neg) return `-${body}`;
  if (signed && mins > 0) return `+${body}`;
  return body;
}
