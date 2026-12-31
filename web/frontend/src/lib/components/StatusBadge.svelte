<script lang="ts">
  interface Props {
    status: string;
    label?: string;
  }
  let { status, label }: Props = $props();

  let badgeClass = $derived.by(() => {
    switch (status) {
      case 'on_site':
        return 'bg-emerald-500/15 text-emerald-400 border-emerald-500/30';
      case 'remote':
        return 'bg-sky-500/15 text-sky-400 border-sky-500/30';
      case 'absent':
        return 'bg-amber-500/15 text-amber-400 border-amber-500/30';
      case 'error':
        return 'bg-rose-500/15 text-rose-400 border-rose-500/30';
      default:
        return 'bg-slate-500/15 text-slate-400 border-slate-500/30';
    }
  });
</script>

<span class={`inline-flex items-center rounded-full border px-2 py-0.5 text-xs font-medium ${badgeClass}`}>
  {label || status}
</span>
