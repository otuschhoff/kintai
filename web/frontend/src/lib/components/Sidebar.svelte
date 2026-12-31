<script lang="ts">
  import {
    CalendarDays,
    Clock,
    Database,
    FileText,
    LayoutDashboard,
    Send,
    Settings,
    ShieldCheck,
    Users
  } from '@lucide/svelte';
  import KintaiLogo from './KintaiLogo.svelte';
  import { i18n } from '../i18n.svelte';
  import type { NavSection, RoleName } from '../types';

  interface Props {
    active: NavSection;
    role: RoleName;
    onSelect: (section: NavSection) => void;
  }
  let { active, role, onSelect }: Props = $props();

  const isHR = $derived(role === 'hr' || role === 'admin');
  const isAdmin = $derived(role === 'admin');

  const items = $derived([
    { id: 'dashboard' as NavSection, label: i18n.t('nav.dashboard'), icon: LayoutDashboard, visible: true },
    { id: 'clock' as NavSection, label: i18n.t('nav.clock'), icon: Clock, visible: true },
    { id: 'timesheet' as NavSection, label: i18n.t('nav.timesheet'), icon: CalendarDays, visible: true },
    { id: 'requests' as NavSection, label: i18n.t('nav.requests'), icon: Send, visible: true },
    { id: 'presence' as NavSection, label: i18n.t('nav.presence'), icon: Users, visible: true },
    { id: 'reports' as NavSection, label: i18n.t('nav.reports'), icon: FileText, visible: true },
    { id: 'hradmin' as NavSection, label: i18n.t('nav.hradmin'), icon: ShieldCheck, visible: isHR },
    { id: 'archive' as NavSection, label: i18n.t('nav.archive'), icon: Database, visible: isAdmin },
    { id: 'settings' as NavSection, label: i18n.t('nav.settings'), icon: Settings, visible: true }
  ]);
</script>

<aside
  class="hidden md:flex md:w-56 md:flex-col border-r shrink-0"
  style="background-color: var(--bg-main); border-color: var(--border-color);"
>
  <div class="flex items-center gap-2.5 px-4 py-4 border-b" style="border-color: var(--border-color);">
    <KintaiLogo size={32} />
    <div>
      <div class="text-sm font-bold tracking-tight">{i18n.t('app.title')}</div>
      <div class="text-[11px]" style="color: var(--text-muted);">{i18n.t('app.subtitle')}</div>
    </div>
  </div>
  <nav class="flex-1 p-2 space-y-1">
    {#each items.filter((it) => it.visible) as item}
      <button
        type="button"
        onclick={() => onSelect(item.id)}
        class="w-full flex items-center gap-2.5 px-3 py-2 rounded-lg text-sm font-medium transition-colors text-left"
        style={active === item.id
          ? 'background-color: var(--bg-card); color: var(--accent);'
          : 'color: var(--text-muted);'}
      >
        <item.icon size={16} />
        <span>{item.label}</span>
      </button>
    {/each}
  </nav>
</aside>
