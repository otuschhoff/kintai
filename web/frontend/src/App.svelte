<script lang="ts">
  import { Globe, LogOut, Moon, Radio, Search, Sun } from '@lucide/svelte';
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
    type MeResponse,
    type MonthlyTimesheet,
    type NavSection,
    type PresenceEntry
  } from './lib/types';

  let active = $state<NavSection>('dashboard');
  let paletteOpen = $state(false);
  let sseLive = $state(false);
  let me = $state<MeResponse | null>(null);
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

  const isReadOnly = $derived(me?.read_only ?? true);
  const roleName = $derived(me?.role_name ?? 'employee');

  async function loadSession(): Promise<void> {
    try {
      me = await api.me();
      await loadDashboard();
    } catch {
      me = null;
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
        {#if active === 'dashboard'}
          <h1 class="text-lg font-bold">{i18n.t('nav.dashboard')}</h1>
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
              <div class="mt-1 text-xl font-bold tabular-nums">{dashboard?.vacation.remaining ?? '0.00'} d</div>
              {#if dashboard?.negative_leave_warning}
                <div class="mt-1 text-xs text-amber-400">{i18n.t('label.negative_leave_warn')}</div>
              {/if}
            </div>
          </div>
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
