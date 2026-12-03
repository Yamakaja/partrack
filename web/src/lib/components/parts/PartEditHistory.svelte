<script lang="ts">
  // "Edit history" link + dialog for a part: every identity edit and user
  // parameter change, from whichever team made it. Global parts are shared, so
  // this is how one team sees what another changed — the accountability behind
  // letting any member correct a shared part. Loaded only when opened.
  import { Dialog } from 'bits-ui';
  import { createQuery } from '@tanstack/svelte-query';
  import { History } from 'lucide-svelte';
  import { getPartHistory, type PartEditEvent } from '$lib/api/parts.js';
  import { formatRelative, formatAbsolute } from '$lib/utils/date.js';

  let { partId }: { partId: string } = $props();

  let open = $state(false);

  const historyQuery = createQuery(() => ({
    queryKey: ['part-history', partId],
    queryFn: () => getPartHistory(partId),
    enabled: open,
  }));

  const fieldLabels: Record<string, string> = {
    mpn: 'MPN',
    manufacturer: 'Manufacturer',
    short_description: 'Short description',
    description: 'Description',
    category: 'Category',
    package: 'Package',
    datasheet_url: 'Datasheet',
    lifecycle_status: 'Lifecycle',
    preferred_parameter_source_id: 'Preferred parameter source',
    aliases: 'Aliases',
  };

  function show(v: unknown): string {
    if (v == null || v === '') return '—';
    if (Array.isArray(v)) return v.length ? v.join(', ') : '—';
    return String(v);
  }

  function changes(ev: PartEditEvent): { field: string; from: string; to: string }[] {
    return Object.entries(ev.diff ?? {}).map(([field, [from, to]]) => ({
      field: fieldLabels[field] ?? field,
      from: show(from),
      to: show(to),
    }));
  }
</script>

<button
  type="button"
  class="inline-flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground hover:underline"
  onclick={() => (open = true)}
>
  <History class="h-3.5 w-3.5" /> Edit history
</button>

<Dialog.Root bind:open>
  <Dialog.Portal>
    <Dialog.Overlay class="fixed inset-0 z-50 bg-black/80" />
    <Dialog.Content class="fixed left-1/2 top-1/2 z-50 w-full max-w-lg max-h-[80vh] overflow-y-auto -translate-x-1/2 -translate-y-1/2 rounded-lg border border-border bg-background p-6 shadow-lg">
      <Dialog.Title class="text-lg font-semibold mb-4">Edit history</Dialog.Title>
      {#if historyQuery.isPending}
        <p class="text-sm text-muted-foreground">Loading…</p>
      {:else if historyQuery.isError}
        <p class="text-sm text-destructive">Couldn't load the history.</p>
      {:else if (historyQuery.data?.items.length ?? 0) === 0}
        <p class="text-sm text-muted-foreground">No edits recorded for this part.</p>
      {:else}
        <ol class="space-y-3">
          {#each historyQuery.data?.items ?? [] as ev (ev.id)}
            <li class="border-b border-border/50 pb-2 text-sm">
              <div class="flex items-baseline justify-between gap-2 text-xs text-muted-foreground">
                <span>
                  <span class="font-medium text-foreground">{ev.actor_label ?? 'Someone'}</span>
                  {#if ev.team_name}· {ev.team_name}{/if}
                </span>
                <time datetime={ev.created_at} title={formatAbsolute(ev.created_at)}>{formatRelative(ev.created_at)}</time>
              </div>
              {#if ev.action === 'part.parameter_set'}
                <p>Set parameter <span class="font-mono">{show(ev.values?.name)}</span> = {show(ev.values?.value)}</p>
              {:else if ev.action === 'part.parameter_removed'}
                <p>Removed parameter <span class="font-mono">{show(ev.values?.name)}</span> ({show(ev.values?.value)})</p>
              {:else}
                {#if ev.values?.via === 'regenerate'}
                  <p class="text-xs text-muted-foreground">Name regenerated from parameters</p>
                {/if}
                <ul class="mt-0.5 space-y-0.5">
                  {#each changes(ev) as c (c.field)}
                    <li>
                      <span class="text-muted-foreground">{c.field}:</span>
                      <span class="line-through decoration-muted-foreground/60">{c.from}</span>
                      → <span class="font-medium">{c.to}</span>
                    </li>
                  {/each}
                </ul>
              {/if}
            </li>
          {/each}
        </ol>
      {/if}
    </Dialog.Content>
  </Dialog.Portal>
</Dialog.Root>
