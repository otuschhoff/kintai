<script lang="ts">
  import { Download } from '@lucide/svelte';
  import { api } from '../api';
  import { i18n } from '../i18n.svelte';

  export interface ColumnDef {
    key: string;
    label: string;
    numeric?: boolean;
  }

  interface Props {
    storageKey: string;
    title: string;
    columns: ColumnDef[];
    rows: Record<string, string>[];
    onRowClick?: (row: Record<string, string>) => void;
  }
  let { storageKey, title, columns, rows, onRowClick }: Props = $props();

  let search = $state('');
  let sortKey = $state('');
  let sortAsc = $state(true);
  let hiddenCols = $state<Record<string, boolean>>({});

  $effect(() => {
    if (typeof localStorage === 'undefined') return;
    try {
      const saved = localStorage.getItem(`kintai.table.${storageKey}`);
      if (saved) hiddenCols = JSON.parse(saved) as Record<string, boolean>;
    } catch {
      // ignore corrupted storage
    }
  });

  function toggleCol(key: string): void {
    hiddenCols = { ...hiddenCols, [key]: !hiddenCols[key] };
    if (typeof localStorage !== 'undefined') {
      localStorage.setItem(`kintai.table.${storageKey}`, JSON.stringify(hiddenCols));
    }
  }

  function toggleSort(key: string): void {
    if (sortKey === key) {
      sortAsc = !sortAsc;
    } else {
      sortKey = key;
      sortAsc = true;
    }
  }

  const visibleColumns = $derived(columns.filter((c) => !hiddenCols[c.key]));

  const filteredRows = $derived.by(() => {
    const q = search.trim().toLowerCase();
    let list = q
      ? rows.filter((r) => visibleColumns.some((c) => (r[c.key] ?? '').toLowerCase().includes(q)))
      : rows;
    if (sortKey) {
      list = [...list].sort((a, b) => {
        const cmp = (a[sortKey] ?? '').localeCompare(b[sortKey] ?? '');
        return sortAsc ? cmp : -cmp;
      });
    }
    return list;
  });

  async function triggerExport(fmt: 'csv' | 'xlsx'): Promise<void> {
    const headers = visibleColumns.map((c) => c.label);
    const dataRows = filteredRows.map((r) => visibleColumns.map((c) => r[c.key] ?? ''));
    const blob = await api.downloadExport(fmt, title, headers, dataRows);
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `${title.toLowerCase().replace(/\s+/g, '-')}.${fmt}`;
    a.click();
    URL.revokeObjectURL(url);
  }
</script>

<div class="rounded-xl border overflow-hidden" style="background-color: var(--bg-main); border-color: var(--border-color);">
  <div class="flex flex-wrap items-center justify-between gap-2 p-3 border-b" style="border-color: var(--border-color);">
    <input
      type="search"
      bind:value={search}
      placeholder="Filter..."
      class="rounded-lg border px-2.5 py-1 text-sm bg-transparent outline-none"
      style="border-color: var(--border-color);"
    />
    <div class="flex flex-wrap items-center gap-1.5">
      {#each columns as col}
        <button
          type="button"
          onclick={() => toggleCol(col.key)}
          class="rounded border px-2 py-0.5 text-xs"
          style={`border-color: var(--border-color); opacity: ${hiddenCols[col.key] ? 0.45 : 1};`}
        >
          {col.label}
        </button>
      {/each}
      <button
        type="button"
        onclick={() => triggerExport('csv')}
        class="inline-flex items-center gap-1 rounded-lg border px-2.5 py-1 text-xs font-medium"
        style="border-color: var(--border-color); color: var(--accent);"
      >
        <Download size={13} />
        {i18n.t('action.export_csv')}
      </button>
      <button
        type="button"
        onclick={() => triggerExport('xlsx')}
        class="inline-flex items-center gap-1 rounded-lg border px-2.5 py-1 text-xs font-medium"
        style="border-color: var(--border-color); color: var(--accent);"
      >
        <Download size={13} />
        {i18n.t('action.export_xlsx')}
      </button>
    </div>
  </div>
  <div class="overflow-x-auto">
    <table class="w-full text-sm border-collapse">
      <thead>
        <tr style="background-color: var(--bg-card);">
          {#each visibleColumns as col}
            <th class={`px-3 py-2 font-semibold border-b ${col.numeric ? 'text-right' : 'text-left'}`} style="border-color: var(--border-color);">
              <button type="button" onclick={() => toggleSort(col.key)} class="hover:underline">
                {col.label}{sortKey === col.key ? (sortAsc ? ' ▲' : ' ▼') : ''}
              </button>
            </th>
          {/each}
        </tr>
      </thead>
      <tbody>
        {#each filteredRows as row}
          <tr
            onclick={() => onRowClick?.(row)}
            class="border-b hover:opacity-90 cursor-pointer"
            style="border-color: var(--border-color);"
          >
            {#each visibleColumns as col}
              <td class={`px-3 py-2 ${col.numeric ? 'text-right tabular-nums' : 'text-left'}`}>
                {row[col.key] ?? ''}
              </td>
            {/each}
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
</div>
