<script lang="ts">
  import { createQuery } from '@tanstack/svelte-query';
  import { PackageMinus } from 'lucide-svelte';
  import { getCheckout, checkoutQueryKey } from '$lib/api/checkouts.js';
  import { linkAction } from '$lib/router/index.svelte.js';
  import { partLabel } from '$lib/utils/partLabel.js';
  import CardShell from './CardShell.svelte';

  // The floating content of a checkout reference. Shares the checkout detail
  // page's query key, so hovering warms navigation and SSE invalidation reaches
  // both.
  let {
    id,
    teamId,
    open,
  }: {
    id: string;
    teamId: string;
    open: boolean;
  } = $props();

  const query = createQuery(() => ({
    queryKey: checkoutQueryKey(teamId, id),
    queryFn: () => getCheckout(teamId, id),
    enabled: open,
    staleTime: 60_000,
  }));

  const checkout = $derived(query.data);
  const totalQty = $derived((checkout?.items ?? []).reduce((n, i) => n + i.quantity, 0));
  const reconciled = $derived((checkout?.items ?? []).filter((i) => i.reconcile_to != null).length);
  // A card is a glance, not the page: name the first few parts and count the rest.
  const SHOWN = 4;

  function when(iso: string): string {
    return new Date(iso).toLocaleString(undefined, {
      day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit',
    });
  }
</script>

<CardShell pending={query.isPending} error={query.isError} errorText="Couldn't load checkout details.">
  {#if checkout}
    <div class="flex gap-3 p-3.5">
      <div class="flex h-14 w-14 shrink-0 items-center justify-center rounded-md border border-border bg-muted">
        <PackageMinus class="h-6 w-6 text-muted-foreground/50" />
      </div>
      <div class="min-w-0 flex-1">
        <p class="text-[13px] font-semibold">Checkout</p>
        <p class="truncate text-[11.5px] text-muted-foreground">
          {checkout.performed_by_display_name} · {when(checkout.performed_at)}
        </p>
        {#if checkout.reason}
          <p class="mt-1.5 line-clamp-2 text-xs leading-relaxed">{checkout.reason}</p>
        {/if}
      </div>
    </div>

    {#if checkout.items.length > 0}
      <div class="border-t border-border px-3.5 py-2">
        <p class="mb-1 text-[10px] uppercase tracking-wider text-muted-foreground">
          {checkout.items.length} part{checkout.items.length === 1 ? '' : 's'} · {totalQty} unit{totalQty === 1 ? '' : 's'}
        </p>
        <ul class="space-y-0.5 text-[11.5px]">
          {#each checkout.items.slice(0, SHOWN) as item (item.id)}
            <li class="flex items-baseline gap-2">
              <span class="min-w-0 flex-1 truncate {item.part_mpn?.trim() ? 'font-mono' : ''}">{partLabel({
                mpn: item.part_mpn,
                short_description: item.part_short_description,
                description: item.part_description,
              })}</span>
              <span class="shrink-0 font-mono tabular-nums text-muted-foreground">×{item.quantity}</span>
            </li>
          {/each}
        </ul>
        {#if checkout.items.length > SHOWN}
          <p class="mt-0.5 text-[11px] text-muted-foreground">and {checkout.items.length - SHOWN} more</p>
        {/if}
        {#if reconciled > 0}
          <p class="mt-1 text-[11px] text-muted-foreground">
            Corrected the recorded count of {reconciled} part{reconciled === 1 ? '' : 's'} first.
          </p>
        {/if}
      </div>
    {/if}

    <div class="flex items-center gap-3.5 border-t border-border px-3.5 py-2 text-[11.5px] font-medium">
      <a
        use:linkAction
        href="/teams/{teamId}/checkouts/{id}"
        class="ml-auto text-muted-foreground hover:text-foreground"
      >
        Open checkout →
      </a>
    </div>
  {/if}
</CardShell>
