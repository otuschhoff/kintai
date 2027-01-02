<script lang="ts">
  import { Globe, LogOut, Moon, Radio, Search, Settings, Sun } from '@lucide/svelte';
  import CommandPalette from './lib/components/CommandPalette.svelte';
  import DataTable from './lib/components/DataTable.svelte';
  import DetailPane from './lib/components/DetailPane.svelte';
  import KintaiLogo from './lib/components/KintaiLogo.svelte';
  import MobileNav from './lib/components/MobileNav.svelte';
  import Sidebar from './lib/components/Sidebar.svelte';
  import StatusBadge from './lib/components/StatusBadge.svelte';
  import { api } from './lib/api';
  import { i18n } from './lib/i18n.svelte';
  import { connectSSE } from './lib/sse';
  import { themeStore } from './lib/theme.svelte';
  import {
    formatMinutes,
    type DashboardResponse,
    type EmployeeSummary,
    type MeResponse,
    type MonthlyTimesheet,
    type NavSection,
    type PresenceEntry,
    type SettingsResponse
  } from './lib/types';

  let active = $state<NavSection>('dashboard');
  let paletteOpen = $state(false);
  let sseLive = $state(false);
  let me = $state<MeResponse | null>(null);
  let settings = $state<SettingsResponse | null>(null);
  let authProviders = $state<{ spnego: boolean; oidc: boolean }>({ spnego: false, oidc: false });
  let authChecked = $state(false);
  let savingReadOnly = $state(false);
  let rotatingKeytab = $state(false);
  let impQuery = $state('');
  let impResults = $state<EmployeeSummary[]>([]);
  let impBusy = $state(false);
  let dashboard = $state<DashboardResponse | null>(null);
  let timesheet = $state<MonthlyTimesheet | null>(null);
  let presence = $state<PresenceEntry[]>([]);
  let archiveTables = $state<string[]>([]);
  let selectedDetail = $state<Record<string, string> | null>(null);
  let statusBanner = $state('');
  let errorBanner = $state('');

  let reqCode = $state('UG');
  let reqFrom = $state(new Date().toISOString().slice(0, 10));
  let reqTo = $state(new Date().toISOString().slice(0, 10));
  let reqComment = $state('');

  const isReadOnly = $derived(settings?.read_only ?? me?.read_only ?? true);
  const roleName = $derived(me?.role_name ?? 'employee');
  const isRealAdmin = $derived(Boolean(me?.is_admin) || roleName === 'admin');
  const keytabRotation = $derived(settings?.keytab_rotation ?? null);

  async function searchImpersonationTargets(): Promise<void> {
    if (!isRealAdmin) return;
    errorBanner = '';
    try {
      impResults = await api.searchEmployees(impQuery);
    } catch (e) {
      errorBanner = e instanceof Error ? e.message : 'Employee search failed';
    }
  }

  async function handleStartImpersonation(companyID: number, employeeNo: number): Promise<void> {
    if (!isRealAdmin || impBusy) return;
    impBusy = true;
    errorBanner = '';
    statusBanner = '';
    try {
      me = await api.startImpersonation(companyID, employeeNo);
      impResults = [];
      active = 'dashboard';
      await loadDashboard();
    } catch (e) {
      errorBanner = e instanceof Error ? e.message : 'Impersonation failed';
    } finally {
      impBusy = false;
    }
  }

  async function handleStopImpersonation(): Promise<void> {
    if (!me?.impersonating || impBusy) return;
    impBusy = true;
    errorBanner = '';
    statusBanner = '';
    try {
      me = await api.stopImpersonation();
      active = 'dashboard';
      await loadDashboard();
    } catch (e) {
      errorBanner = e instanceof Error ? e.message : 'Failed to stop impersonation';
    } finally {
      impBusy = false;
    }
  }

  async function loadSession(): Promise<void> {
    try {
      me = await api.me();
      settings = await api.settings().catch(() => null);
      authChecked = true;
      await loadDashboard();
      return;
    } catch {
      me = null;
    }
    try {
      const pResp = await fetch('/api/v1/auth/providers', { credentials: 'same-origin' });
      if (pResp.ok) {
        authProviders = (await pResp.json()) as { spnego: boolean; oidc: boolean };
      }
      if (authProviders.spnego) {
        const sResp = await fetch('/auth/spnego', { credentials: 'same-origin' });
        if (sResp.ok) {
          me = await api.me();
          settings = await api.settings().catch(() => null);
          authChecked = true;
          await loadDashboard();
          return;
        }
      }
    } catch {
      // leave unauthenticated so sign-in controls are displayed
    }
    authChecked = true;
  }

  async function signInSPNEGO(): Promise<void> {
    errorBanner = '';
    try {
      const resp = await fetch('/auth/spnego', { credentials: 'same-origin' });
      if (!resp.ok) {
        errorBanner = `Kerberos SSO failed (HTTP ${resp.status})`;
        return;
      }
      await loadSession();
    } catch (e) {
      errorBanner = e instanceof Error ? e.message : 'Kerberos SSO failed';
    }
  }

  async function handleToggleReadOnly(): Promise<void> {
    if (roleName !== 'admin' || savingReadOnly) return;
    savingReadOnly = true;
    errorBanner = '';
    statusBanner = '';
    try {
      const next = !isReadOnly;
      settings = await api.setReadOnly(next);
      if (me) me = { ...me, read_only: settings.read_only };
      statusBanner = settings.read_only
        ? i18n.t('settings.read_only_active')
        : i18n.t('settings.writes_enabled');
    } catch (e) {
      errorBanner = e instanceof Error ? e.message : 'Failed to update read-only mode';
    } finally {
      savingReadOnly = false;
    }
  }

  async function handleRotateKeytab(): Promise<void> {
    if (roleName !== 'admin' || rotatingKeytab || !settings?.keytab_rotation?.enabled) return;
    rotatingKeytab = true;
    errorBanner = '';
    statusBanner = '';
    try {
      const resp = await api.rotateKeytab();
      if (resp.keytab_rotation && settings) {
        settings = { ...settings, keytab_rotation: resp.keytab_rotation };
      }
      const suffix = resp.reload_warning ? ` (Warning: ${resp.reload_warning})` : '';
      statusBanner = `Rotated Kerberos keytab for ${resp.principal}${resp.realm ? `@${resp.realm}` : ''} (KVNO ${resp.previous_kvno} -> ${resp.new_kvno}).${suffix}`;
    } catch (e) {
      errorBanner = e instanceof Error ? e.message : 'Kerberos keytab rotation failed';
    } finally {
      rotatingKeytab = false;
    }
  }

  async function loadDashboard(): Promise<void> {
    try {
      dashboard = await api.dashboard();
    } catch (e) {
      errorBanner = e instanceof Error ? e.message : 'Failed to load dashboard';
    }
  }

  async function loadSection(section: NavSection): Promise<void> {
    active = section;
    errorBanner = '';
    selectedDetail = null;
    try {
      if (section === 'dashboard') {
        dashboard = await api.dashboard();
      } else if (section === 'timesheet') {
        const now = new Date();
        timesheet = await api.timesheet(now.getFullYear(), now.getMonth() + 1);
      } else if (section === 'presence') {
        presence = await api.presence();
      } else if (section === 'archive') {
        archiveTables = await api.archiveTables();
      } else if (section === 'settings') {
        settings = await api.settings();
      }
    } catch (e) {
      errorBanner = e instanceof Error ? e.message : 'Failed to load section';
    }
  }

  async function handleClock(action: string): Promise<void> {
    if (isReadOnly) return;
    errorBanner = '';
    try {
      await api.clock(action);
      statusBanner = `Clock action ${action} recorded.`;
      await loadDashboard();
    } catch (e) {
      errorBanner = e instanceof Error ? e.message : 'Clock action failed';
    }
  }

  async function handleSubmitAbsence(ev: SubmitEvent): Promise<void> {
    ev.preventDefault();
    if (isReadOnly) return;
    errorBanner = '';
    try {
      await api.submitAbsence({
        booking_code: reqCode,
        from_date: `${reqFrom}T00:00:00Z`,
        to_date: `${reqTo}T00:00:00Z`,
        comment: reqComment
      });
      statusBanner = 'Absence request submitted.';
      reqComment = '';
    } catch (e) {
      errorBanner = e instanceof Error ? e.message : 'Request failed';
    }
  }

  async function handlePDFDownload(reportType: string): Promise<void> {
    errorBanner = '';
    try {
      const blob = await api.downloadPDF(reportType, i18n.locale, {
        EmployeeName: me?.identity.display_name || me?.identity.principal || '',
        Period: new Date().toISOString().slice(0, 7)
      });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `${reportType}-${i18n.locale}.pdf`;
      a.click();
      URL.revokeObjectURL(url);
    } catch (e) {
      errorBanner = e instanceof Error ? e.message : 'PDF download failed';
    }
  }

  $effect(() => {
    void loadSession();
    const stopSSE = connectSSE(
      () => {
        if (active === 'dashboard') void loadDashboard();
      },
      (connected) => {
        sseLive = connected;
      }
    );
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        paletteOpen = !paletteOpen;
      } else if (e.key === 'Escape') {
        paletteOpen = false;
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => {
      stopSSE();
      window.removeEventListener('keydown', onKeyDown);
    };
  });
</script>

<div class="min-h-screen flex pb-14 md:pb-0">
  <Sidebar {active} role={roleName} onSelect={loadSection} />

  <div class="flex-1 flex flex-col min-w-0">
    <header
      class="flex items-center justify-between gap-2 px-4 py-2.5 border-b"
      style="background-color: var(--bg-main); border-color: var(--border-color);"
    >
      <div class="flex items-center gap-2">
        <div class="flex md:hidden items-center gap-1.5 mr-1">
          <KintaiLogo size={26} />
          <span class="text-sm font-bold tracking-tight">{i18n.t('app.title')}</span>
        </div>
        <button
          type="button"
          onclick={() => (paletteOpen = true)}
          class="inline-flex items-center gap-2 rounded-lg border px-3 py-1.5 text-xs"
          style="border-color: var(--border-color); color: var(--text-muted);"
        >
          <Search size={14} />
          <span>{i18n.t('action.search')}</span>
        </button>
      </div>

      <div class="flex items-center gap-2">
        <span class="inline-flex items-center gap-1 text-xs" style="color: var(--text-muted);">
          <Radio size={13} class={sseLive ? 'text-emerald-400' : 'text-slate-500'} />
          {sseLive ? i18n.t('label.live') : i18n.t('label.offline')}
        </span>
        <label
          class="inline-flex items-center gap-1 rounded-lg border px-2 py-1 text-xs font-medium"
          style="border-color: var(--border-color);"
        >
          <Globe size={13} />
          <select
            aria-label="Language"
            value={i18n.preference}
            onchange={(e) => i18n.set((e.currentTarget as HTMLSelectElement).value as 'auto' | 'en' | 'de')}
            class="bg-transparent text-xs font-medium outline-none cursor-pointer"
          >
            <option value="auto">Auto ({i18n.detected.toUpperCase()})</option>
            <option value="en">EN</option>
            <option value="de">DE</option>
          </select>
        </label>
        <button
          type="button"
          onclick={() => themeStore.cycle()}
          class="inline-flex items-center gap-1 rounded-lg border px-2 py-1 text-xs"
          style="border-color: var(--border-color);"
          aria-label="Toggle theme"
        >
          {#if themeStore.resolved === 'dark'}
            <Moon size={13} />
          {:else}
            <Sun size={13} />
          {/if}
          {themeStore.preference}
        </button>
        <button
          type="button"
          onclick={() => loadSection('settings')}
          class="inline-flex items-center gap-1 rounded-lg border px-2 py-1 text-xs"
          style="border-color: var(--border-color);"
          aria-label={i18n.t('nav.settings')}
          title={i18n.t('nav.settings')}
        >
          <Settings size={13} />
        </button>
        {#if me}
          <button
            type="button"
            onclick={() => api.logout().then(() => (me = null))}
            class="inline-flex items-center gap-1 rounded-lg border px-2 py-1 text-xs"
            style="border-color: var(--border-color);"
          >
            <LogOut size={13} />
            {i18n.t('action.logout')}
          </button>
        {/if}
      </div>
    </header>

    {#if me?.impersonating}
      <div class="flex items-center justify-between gap-2 px-4 py-2 text-xs font-medium bg-indigo-500/20 text-indigo-300 border-b border-indigo-500/40">
        <span>
          Impersonating <strong>{me.identity.display_name || me.identity.principal}</strong>
          ({me.identity.company_id}/{me.identity.employee_no}) — admin: {me.original_principal}
        </span>
        <button
          type="button"
          disabled={impBusy}
          onclick={handleStopImpersonation}
          class="rounded-md border border-indigo-400/50 px-2.5 py-0.5 text-xs font-semibold hover:bg-indigo-500/30"
        >
          Stop Impersonating
        </button>
      </div>
    {/if}
    {#if isReadOnly}
      <div class="px-4 py-2 text-xs font-medium bg-amber-500/15 text-amber-400 border-b border-amber-500/30">
        {i18n.t('label.read_only')}
      </div>
    {/if}
    {#if errorBanner}
      <div class="px-4 py-2 text-xs bg-rose-500/15 text-rose-400 border-b border-rose-500/30">
        {errorBanner}
      </div>
    {/if}
    {#if statusBanner}
      <div class="px-4 py-2 text-xs bg-emerald-500/15 text-emerald-400 border-b border-emerald-500/30">
        {statusBanner}
      </div>
    {/if}

    <div class="flex-1 flex min-h-0">
      <main class="flex-1 p-4 md:p-6 overflow-y-auto space-y-4">
        {#if authChecked && !me}
          <div
            class="max-w-md mx-auto mt-10 rounded-xl border p-6 space-y-4 text-center"
            style="background-color: var(--bg-main); border-color: var(--border-color);"
          >
            <div class="flex justify-center"><KintaiLogo size={56} /></div>
            <div>
              <h1 class="text-lg font-bold">{i18n.t('app.title')}</h1>
              <p class="text-xs mt-1" style="color: var(--text-muted);">{i18n.t('app.subtitle')}</p>
            </div>
            <div class="flex flex-col gap-2">
              {#if authProviders.spnego}
                <button
                  type="button"
                  onclick={signInSPNEGO}
                  class="w-full rounded-lg px-4 py-2 text-sm font-semibold text-slate-950"
                  style="background-color: var(--accent);"
                >
                  Sign in with Kerberos SSO (SPNEGO)
                </button>
              {/if}
              {#if authProviders.oidc}
                <a
                  href="/auth/oidc/login"
                  class="w-full inline-block rounded-lg border px-4 py-2 text-sm font-medium"
                  style="border-color: var(--border-color);"
                >
                  Sign in with Microsoft Entra ID (OIDC)
                </a>
              {/if}
            </div>
          </div>
        {:else if active === 'dashboard'}
          <h1 class="text-lg font-bold">{i18n.t('nav.dashboard')}</h1>
          {#if dashboard?.unbound}
            <div
              class="max-w-2xl rounded-xl border p-5 space-y-4"
              style="background-color: var(--bg-main); border-color: var(--border-color);"
            >
              <div>
                <h2 class="text-sm font-bold">Admin Console ({me?.identity.principal})</h2>
                <p class="text-xs mt-1" style="color: var(--text-muted);">
                  This account is signed in with the <strong>{roleName}</strong> role and has no linked personal HR employee record.
                  Use the navigation menu or impersonate an employee below to view their dashboard, timesheet, and leave balances.
                </p>
              </div>
              {#if isRealAdmin}
                <form
                  onsubmit={(e) => {
                    e.preventDefault();
                    searchImpersonationTargets();
                  }}
                  class="flex gap-2"
                >
                  <input
                    type="text"
                    bind:value={impQuery}
                    placeholder="Search employee name or email to impersonate..."
                    class="flex-1 rounded-lg border px-2.5 py-1.5 text-xs bg-transparent"
                    style="border-color: var(--border-color);"
                  />
                  <button
                    type="submit"
                    class="rounded-lg px-3 py-1.5 text-xs font-semibold text-slate-950"
                    style="background-color: var(--accent);"
                  >
                    Search
                  </button>
                </form>
                {#if impResults.length > 0}
                  <div class="divide-y rounded-lg border text-xs" style="border-color: var(--border-color);">
                    {#each impResults as emp}
                      <div class="flex items-center justify-between gap-2 px-3 py-2">
                        <div>
                          <div class="font-medium">{emp.first_name} {emp.last_name}</div>
                          <div style="color: var(--text-muted);">{emp.department} · {emp.key.company_id}/{emp.key.employee_no} {emp.email ? `· ${emp.email}` : ''}</div>
                        </div>
                        <button
                          type="button"
                          disabled={impBusy}
                          onclick={() => handleStartImpersonation(emp.key.company_id, emp.key.employee_no)}
                          class="rounded-md border px-2.5 py-1 font-medium hover:opacity-80"
                          style="border-color: var(--border-color);"
                        >
                          Impersonate
                        </button>
                      </div>
                    {/each}
                  </div>
                {/if}
              {/if}
            </div>
          {:else}
            <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
              <div class="rounded-xl border p-4" style="background-color: var(--bg-main); border-color: var(--border-color);">
                <div class="text-xs" style="color: var(--text-muted);">{i18n.t('label.status')}</div>
                <div class="mt-2"><StatusBadge status={dashboard?.status ?? 'clocked_out'} /></div>
              </div>
              <div class="rounded-xl border p-4" style="background-color: var(--bg-main); border-color: var(--border-color);">
                <div class="text-xs" style="color: var(--text-muted);">{i18n.t('label.elapsed_today')}</div>
                <div class="mt-1 text-xl font-bold tabular-nums">{formatMinutes(dashboard?.live_elapsed_minutes ?? 0)}</div>
              </div>
              <div class="rounded-xl border p-4" style="background-color: var(--bg-main); border-color: var(--border-color);">
                <div class="text-xs" style="color: var(--text-muted);">{i18n.t('label.flextime')}</div>
                <div class="mt-1 text-xl font-bold tabular-nums">{formatMinutes(dashboard?.flextime_total_minutes ?? 0, true)}</div>
              </div>
              <div class="rounded-xl border p-4" style="background-color: var(--bg-main); border-color: var(--border-color);">
                <div class="text-xs" style="color: var(--text-muted);">{i18n.t('label.vacation_remaining')}</div>
                <div class="mt-1 text-xl font-bold tabular-nums">{dashboard?.vacation?.remaining ?? '0.00'} d</div>
                {#if dashboard?.negative_leave_warning}
                  <div class="mt-1 text-xs text-amber-400">{i18n.t('label.negative_leave_warn')}</div>
                {/if}
              </div>
            </div>
          {/if}
        {:else if active === 'clock'}
          <h1 class="text-lg font-bold">{i18n.t('nav.clock')}</h1>
          <div class="grid grid-cols-2 sm:grid-cols-4 gap-3 max-w-2xl">
            {#each [
              { code: 'B1', label: i18n.t('action.clock_in') },
              { code: 'B2', label: i18n.t('action.clock_out') },
              { code: 'B6', label: i18n.t('action.mobile_work') },
              { code: 'B5', label: i18n.t('action.home_office') }
            ] as btn}
              <button
                type="button"
                disabled={isReadOnly}
                onclick={() => handleClock(btn.code)}
                class="rounded-xl border p-4 text-sm font-semibold disabled:opacity-40"
                style="background-color: var(--bg-main); border-color: var(--border-color);"
              >
                {btn.label}
              </button>
            {/each}
          </div>
        {:else if active === 'timesheet'}
          <h1 class="text-lg font-bold">{i18n.t('nav.timesheet')}</h1>
          <DataTable
            storageKey="timesheet"
            title="Timesheet"
            columns={[
              { key: 'date', label: 'Date' },
              { key: 'target', label: 'Target', numeric: true },
              { key: 'actual', label: 'Actual', numeric: true },
              { key: 'break', label: 'Break', numeric: true },
              { key: 'balance', label: 'Balance', numeric: true },
              { key: 'code', label: 'Code' }
            ]}
            rows={(timesheet?.days ?? []).map((d) => ({
              date: d.date.slice(0, 10),
              target: formatMinutes(d.target_minutes),
              actual: formatMinutes(d.actual_minutes),
              break: formatMinutes(d.break_minutes),
              balance: formatMinutes(d.balance_minutes, true),
              code: d.calendar_code_1
            }))}
            onRowClick={(r) => (selectedDetail = r)}
          />
        {:else if active === 'requests'}
          <h1 class="text-lg font-bold">{i18n.t('nav.requests')}</h1>
          <form
            onsubmit={handleSubmitAbsence}
            class="max-w-lg rounded-xl border p-4 space-y-3"
            style="background-color: var(--bg-main); border-color: var(--border-color);"
          >
            <div class="grid grid-cols-1 sm:grid-cols-3 gap-2">
              <select bind:value={reqCode} class="rounded-lg border px-2 py-1.5 text-sm bg-transparent" style="border-color: var(--border-color);">
                <option value="UG">UG - Vacation</option>
                <option value="UH">UH - Half Day</option>
                <option value="DR">DR - Business Trip</option>
                <option value="GLZ">GLZ - Flextime Off</option>
              </select>
              <input type="date" bind:value={reqFrom} class="rounded-lg border px-2 py-1.5 text-sm bg-transparent" style="border-color: var(--border-color);" />
              <input type="date" bind:value={reqTo} class="rounded-lg border px-2 py-1.5 text-sm bg-transparent" style="border-color: var(--border-color);" />
            </div>
            <input
              type="text"
              bind:value={reqComment}
              placeholder="Comment..."
              class="w-full rounded-lg border px-2.5 py-1.5 text-sm bg-transparent"
              style="border-color: var(--border-color);"
            />
            <button
              type="submit"
              disabled={isReadOnly}
              class="rounded-lg px-4 py-1.5 text-sm font-semibold text-slate-950 disabled:opacity-40"
              style="background-color: var(--accent);"
            >
              {i18n.t('action.submit')}
            </button>
          </form>
        {:else if active === 'presence'}
          <h1 class="text-lg font-bold">{i18n.t('nav.presence')}</h1>
          <DataTable
            storageKey="presence"
            title="Presence"
            columns={[
              { key: 'name', label: 'Employee' },
              { key: 'department', label: 'Department' },
              { key: 'status', label: 'Status' },
              { key: 'since', label: 'Since' },
              { key: 'return', label: 'Expected Return' }
            ]}
            rows={presence.map((p) => ({
              name: p.display_name,
              department: p.department,
              status: p.status_label || p.status,
              since: p.since_hhmm ?? '',
              return: p.expected_return?.slice(0, 10) ?? ''
            }))}
            onRowClick={(r) => (selectedDetail = r)}
          />
        {:else if active === 'reports'}
          <h1 class="text-lg font-bold">{i18n.t('nav.reports')} ({i18n.locale.toUpperCase()})</h1>
          <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
            {#each ['timesheet', 'annual_calendar', 'vacation_balance', 'absence_plan', 'time_accounts', 'sickness_report', 'booking_days_by_key', 'booking_errors'] as rt}
              <button
                type="button"
                onclick={() => handlePDFDownload(rt)}
                class="rounded-xl border p-4 text-left text-sm font-medium hover:opacity-90"
                style="background-color: var(--bg-main); border-color: var(--border-color);"
              >
                {rt} (PDF)
              </button>
            {/each}
          </div>
        {:else if active === 'archive'}
          <h1 class="text-lg font-bold">{i18n.t('nav.archive')}</h1>
          <DataTable
            storageKey="archive"
            title="Archived Tables"
            columns={[{ key: 'table', label: 'Table Name' }]}
            rows={archiveTables.map((t) => ({ table: t }))}
          />
        {:else if active === 'settings'}
          <div class="max-w-2xl space-y-4">
            <div>
              <h1 class="text-lg font-bold">{i18n.t('settings.title')}</h1>
              <p class="text-xs mt-0.5" style="color: var(--text-muted);">{i18n.t('settings.subtitle')}</p>
            </div>

            <section
              class="rounded-xl border p-4 space-y-3"
              style="background-color: var(--bg-main); border-color: var(--border-color);"
            >
              <div class="flex items-center justify-between gap-2">
                <h2 class="text-sm font-bold">{i18n.t('settings.read_only_title')}</h2>
                <StatusBadge
                  status={isReadOnly ? 'absent' : 'on_site'}
                  label={isReadOnly ? i18n.t('settings.read_only_active') : i18n.t('settings.writes_enabled')}
                />
              </div>
              <p class="text-xs" style="color: var(--text-muted);">{i18n.t('settings.read_only_desc')}</p>
              {#if roleName !== 'admin'}
                <p class="text-xs" style="color: var(--text-muted);">{i18n.t('settings.admin_only')}</p>
              {/if}
              <button
                type="button"
                role="switch"
                aria-checked={isReadOnly}
                disabled={roleName !== 'admin' || savingReadOnly}
                onclick={handleToggleReadOnly}
                class="rounded-lg px-3.5 py-1.5 text-xs font-semibold disabled:opacity-40"
                style={isReadOnly
                  ? 'background-color: var(--accent); color: #0f172a;'
                  : 'border: 1px solid var(--border-color);'}
              >
                {savingReadOnly ? '...' : isReadOnly ? i18n.t('settings.disable_read_only') : i18n.t('settings.enable_read_only')}
              </button>
            </section>

            {#if keytabRotation}
              <section
                class="rounded-xl border p-4 space-y-3"
                style="background-color: var(--bg-main); border-color: var(--border-color);"
              >
                <div class="flex items-center justify-between gap-2">
                  <h2 class="text-sm font-bold">Kerberos Keytab &amp; Principal Rotation</h2>
                  <StatusBadge
                    status={keytabRotation.enabled ? 'on_site' : 'clocked_out'}
                    label={keytabRotation.enabled ? 'AUTO-ROTATION ACTIVE' : 'DISABLED'}
                  />
                </div>
                <p class="text-xs" style="color: var(--text-muted);">
                  Rotates the service principal password over RFC 3244 (kpasswd) via adkit, updates all configured SPNs atomically, retains the prior KVNO, and hot-reloads the SPNEGO acceptor without restart.
                </p>
                {#if keytabRotation.enabled}
                  <dl class="grid grid-cols-2 gap-1.5 text-xs">
                    {#if keytabRotation.principal}
                      <dt style="color: var(--text-muted);">Principal</dt>
                      <dd class="font-medium">{keytabRotation.principal}{keytabRotation.realm ? `@${keytabRotation.realm}` : ''}</dd>
                    {/if}
                    {#if keytabRotation.current_kvno}
                      <dt style="color: var(--text-muted);">Current KVNO</dt>
                      <dd class="font-medium tabular-nums">{keytabRotation.current_kvno}</dd>
                    {/if}
                    {#if keytabRotation.interval}
                      <dt style="color: var(--text-muted);">Interval</dt>
                      <dd class="font-medium">{keytabRotation.interval}</dd>
                    {/if}
                    {#if keytabRotation.last_rotated_at}
                      <dt style="color: var(--text-muted);">Last Rotated</dt>
                      <dd class="font-medium tabular-nums">{keytabRotation.last_rotated_at}</dd>
                    {/if}
                    {#if keytabRotation.next_rotation_at}
                      <dt style="color: var(--text-muted);">Next Due</dt>
                      <dd class="font-medium tabular-nums">{keytabRotation.next_rotation_at}</dd>
                    {/if}
                  </dl>
                  {#if keytabRotation.last_error}
                    <p class="text-xs text-rose-400">Last rotation error: {keytabRotation.last_error}</p>
                  {/if}
                  <button
                    type="button"
                    disabled={roleName !== 'admin' || rotatingKeytab}
                    onclick={handleRotateKeytab}
                    class="rounded-lg border px-3.5 py-1.5 text-xs font-semibold disabled:opacity-40"
                    style="border-color: var(--border-color);"
                  >
                    {rotatingKeytab ? 'Rotating...' : 'Rotate Keytab Now'}
                  </button>
                {/if}
              </section>
            {/if}

            <section
              class="rounded-xl border p-4 space-y-2"
              style="background-color: var(--bg-main); border-color: var(--border-color);"
            >
              <h2 class="text-sm font-bold">{i18n.t('settings.language_title')}</h2>
              <p class="text-xs" style="color: var(--text-muted);">{i18n.t('settings.language_desc')}</p>
              <select
                aria-label={i18n.t('settings.language_title')}
                value={i18n.preference}
                onchange={(e) => i18n.set((e.currentTarget as HTMLSelectElement).value as 'auto' | 'en' | 'de')}
                class="rounded-lg border px-2.5 py-1.5 text-xs bg-transparent"
                style="border-color: var(--border-color);"
              >
                <option value="auto">Auto ({i18n.detected.toUpperCase()})</option>
                <option value="en">English (EN)</option>
                <option value="de">Deutsch (DE)</option>
              </select>
            </section>

            <section
              class="rounded-xl border p-4 space-y-2"
              style="background-color: var(--bg-main); border-color: var(--border-color);"
            >
              <h2 class="text-sm font-bold">{i18n.t('settings.appearance_title')}</h2>
              <p class="text-xs" style="color: var(--text-muted);">{i18n.t('settings.appearance_desc')}</p>
              <button
                type="button"
                onclick={() => themeStore.cycle()}
                class="rounded-lg border px-3 py-1.5 text-xs font-medium"
                style="border-color: var(--border-color);"
              >
                {themeStore.preference} ({themeStore.resolved})
              </button>
            </section>

            <section
              class="rounded-xl border p-4 space-y-2"
              style="background-color: var(--bg-main); border-color: var(--border-color);"
            >
              <h2 class="text-sm font-bold">{i18n.t('settings.runtime_title')}</h2>
              <dl class="grid grid-cols-2 gap-2 text-xs">
                <dt style="color: var(--text-muted);">Principal</dt>
                <dd class="font-medium">{me?.identity.principal ?? '—'}</dd>
                <dt style="color: var(--text-muted);">Role / Provider</dt>
                <dd class="font-medium">{roleName} ({me?.identity.provider ?? '—'})</dd>
                <dt style="color: var(--text-muted);">Storage Mode</dt>
                <dd class="font-medium">{settings?.storage_mode ?? '—'}</dd>
                <dt style="color: var(--text-muted);">Notify Mode</dt>
                <dd class="font-medium">{settings?.notify_mode ?? '—'}</dd>
              </dl>
            </section>

            {#if isRealAdmin}
              <section
                class="rounded-xl border p-4 space-y-3"
                style="background-color: var(--bg-main); border-color: var(--border-color);"
              >
                <h2 class="text-sm font-bold">Impersonate User (Admin)</h2>
                <p class="text-xs" style="color: var(--text-muted);">
                  View kintai as another employee (works even in read-only mode; audited under your admin principal).
                </p>
                {#if me?.impersonating}
                  <button
                    type="button"
                    disabled={impBusy}
                    onclick={handleStopImpersonation}
                    class="rounded-lg border px-3 py-1.5 text-xs font-semibold"
                    style="border-color: var(--border-color);"
                  >
                    Stop Impersonating ({me.identity.display_name || me.identity.principal})
                  </button>
                {:else}
                  <form
                    onsubmit={(e) => {
                      e.preventDefault();
                      searchImpersonationTargets();
                    }}
                    class="flex gap-2"
                  >
                    <input
                      type="text"
                      bind:value={impQuery}
                      placeholder="Name or email..."
                      class="flex-1 rounded-lg border px-2.5 py-1.5 text-xs bg-transparent"
                      style="border-color: var(--border-color);"
                    />
                    <button
                      type="submit"
                      class="rounded-lg px-3 py-1.5 text-xs font-semibold text-slate-950"
                      style="background-color: var(--accent);"
                    >
                      Search
                    </button>
                  </form>
                  {#if impResults.length > 0}
                    <div class="divide-y rounded-lg border text-xs" style="border-color: var(--border-color);">
                      {#each impResults as emp}
                        <div class="flex items-center justify-between gap-2 px-3 py-2">
                          <div>
                            <div class="font-medium">{emp.first_name} {emp.last_name}</div>
                            <div style="color: var(--text-muted);">{emp.department} · {emp.key.company_id}/{emp.key.employee_no}</div>
                          </div>
                          <button
                            type="button"
                            disabled={impBusy}
                            onclick={() => handleStartImpersonation(emp.key.company_id, emp.key.employee_no)}
                            class="rounded-md border px-2.5 py-1 font-medium hover:opacity-80"
                            style="border-color: var(--border-color);"
                          >
                            Impersonate
                          </button>
                        </div>
                      {/each}
                    </div>
                  {/if}
                {/if}
              </section>
            {/if}
          </div>
        {:else}
          <h1 class="text-lg font-bold">{i18n.t('nav.hradmin')}</h1>
          <p class="text-sm" style="color: var(--text-muted);">
            HR administration APIs active (read_only={String(isReadOnly)}).
          </p>
        {/if}
      </main>

      <DetailPane title="Details" open={selectedDetail !== null} onClose={() => (selectedDetail = null)}>
        {#if selectedDetail}
          <dl class="space-y-2 text-sm">
            {#each Object.entries(selectedDetail) as [k, v]}
              <div>
                <dt class="text-xs uppercase" style="color: var(--text-muted);">{k}</dt>
                <dd class="font-medium tabular-nums">{v || '—'}</dd>
              </div>
            {/each}
          </dl>
        {/if}
      </DetailPane>
    </div>
  </div>
</div>

<MobileNav {active} onSelect={loadSection} />
<CommandPalette open={paletteOpen} role={roleName} onClose={() => (paletteOpen = false)} onNavigate={loadSection} />
