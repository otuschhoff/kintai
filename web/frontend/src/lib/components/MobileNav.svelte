<script lang="ts">
  import { CalendarDays, Clock, LayoutDashboard, Send, Users } from '@lucide/svelte';
  import { i18n } from '../i18n.svelte';
  import type { NavSection } from '../types';

  interface Props {
    active: NavSection;
    onSelect: (section: NavSection) => void;
  }
  let { active, onSelect }: Props = $props();

  const items = $derived([
    { id: 'dashboard' as NavSection, label: i18n.t('nav.dashboard'), icon: LayoutDashboard },
    { id: 'clock' as NavSection, label: i18n.t('nav.clock'), icon: Clock },
    { id: 'timesheet' as NavSection, label: i18n.t('nav.timesheet'), icon: CalendarDays },
    { id: 'requests' as NavSection, label: i18n.t('nav.requests'), icon: Send },
    { id: 'presence' as NavSection, label: i18n.t('nav.presence'), icon: Users }
  ]);
</script>

<nav
  class="md:hidden fixed bottom-0 inset-x-0 z-30 flex justify-around border-t py-1.5"
  style="background-color: var(--bg-main); border-color: var(--border-color);"
>
  {#each items as item}
    <button
      type="button"
      onclick={() => onSelect(item.id)}
      class="flex flex-col items-center gap-0.5 px-2 py-1 text-[11px]"
      style={active === item.id ? 'color: var(--accent);' : 'color: var(--text-muted);'}
    >
      <item.icon size={18} />
      <span>{item.label}</span>
    </button>
  {/each}
</nav>
