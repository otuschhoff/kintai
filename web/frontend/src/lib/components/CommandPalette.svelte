<script lang="ts">
  import { Search } from '@lucide/svelte';
  import { i18n } from '../i18n.svelte';
  import { themeStore } from '../theme.svelte';
  import type { NavSection, RoleName } from '../types';

  interface Props {
    open: boolean;
    role: RoleName;
    onClose: () => void;
    onNavigate: (section: NavSection) => void;
  }
  let { open, role, onClose, onNavigate }: Props = $props();
  let query = $state('');

  const actions = $derived([
    { label: i18n.t('nav.dashboard'), run: () => onNavigate('dashboard') },
    { label: i18n.t('nav.clock'), run: () => onNavigate('clock') },
    { label: i18n.t('nav.timesheet'), run: () => onNavigate('timesheet') },
    { label: i18n.t('nav.requests'), run: () => onNavigate('requests') },
    { label: i18n.t('nav.presence'), run: () => onNavigate('presence') },
    { label: i18n.t('nav.reports'), run: () => onNavigate('reports') },
    ...(role === 'hr' || role === 'admin' ? [{ label: i18n.t('nav.hradmin'), run: () => onNavigate('hradmin') }] : []),
    ...(role === 'admin' ? [{ label: i18n.t('nav.archive'), run: () => onNavigate('archive') }] : []),
    { label: i18n.t('nav.settings'), run: () => onNavigate('settings') },
    { label: 'Toggle Theme (Dark / Light / System)', run: () => themeStore.cycle() },
    { label: 'Language: Auto (Browser)', run: () => i18n.set('auto') },
    { label: 'Language: English (EN)', run: () => i18n.set('en') },
    { label: 'Language: Deutsch (DE)', run: () => i18n.set('de') }
  ]);

  const filtered = $derived(
    actions.filter((a) => a.label.toLowerCase().includes(query.trim().toLowerCase()))
  );

  function execute(fn: () => void): void {
    fn();
    query = '';
    onClose();
  }
</script>

{#if open}
  <div
    class="fixed inset-0 z-50 flex items-start justify-center bg-black/50 pt-20 px-4"
    role="dialog"
    aria-modal="true"
  >
    <div
      class="w-full max-w-lg rounded-xl border shadow-2xl overflow-hidden"
      style="background-color: var(--bg-main); border-color: var(--border-color);"
    >
      <div class="flex items-center gap-2 px-3 py-2.5 border-b" style="border-color: var(--border-color);">
        <Search size={16} />
        <input
          type="text"
          bind:value={query}
          placeholder={i18n.t('action.search')}
          class="w-full bg-transparent text-sm outline-none"
        />
        <button type="button" onclick={onClose} class="text-xs px-2 py-0.5 rounded border" style="border-color: var(--border-color);">
          Esc
        </button>
      </div>
      <div class="max-h-72 overflow-y-auto p-1.5">
        {#each filtered as act}
          <button
            type="button"
            onclick={() => execute(act.run)}
            class="w-full text-left px-3 py-2 rounded-lg text-sm hover:opacity-80"
          >
            {act.label}
          </button>
        {/each}
      </div>
    </div>
  </div>
{/if}
