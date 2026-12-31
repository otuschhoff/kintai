<script lang="ts">
  import type { Snippet } from 'svelte';

  interface Props {
    title: string;
    open: boolean;
    onClose: () => void;
    children: Snippet;
  }
  let { title, open, onClose, children }: Props = $props();
</script>

{#if open}
  <aside
    class="w-full md:w-96 shrink-0 border-l p-4 overflow-y-auto"
    style="background-color: var(--bg-main); border-color: var(--border-color);"
  >
    <div class="flex items-center justify-between pb-3 mb-3 border-b" style="border-color: var(--border-color);">
      <h3 class="text-sm font-semibold">{title}</h3>
      <button type="button" onclick={onClose} class="text-xs px-2 py-0.5 rounded border" style="border-color: var(--border-color);">
        ✕
      </button>
    </div>
    {@render children()}
  </aside>
{/if}
