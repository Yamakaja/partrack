<script lang="ts">
  import { createQuery } from '@tanstack/svelte-query';
  import { getCheckout, checkoutQueryKey } from '$lib/api/checkouts.js';
  import Topbar from '$lib/components/layout/Topbar.svelte';
  import MetadataCard from '$lib/components/common/MetadataCard.svelte';
  import PartCell from '$lib/components/parts/PartCell.svelte';
  import ObjectRef from '$lib/components/objectref/ObjectRef.svelte';
  import UserRef from '$lib/components/objectref/UserRef.svelte';
  import { DataTable, LocalDataSource } from '$lib/components/table/index.js';
  import type { ColumnSpec } from '$lib/components/table/index.js';
  import { partLabel } from '$lib/utils/partLabel.js';
  import type { CheckoutLineItem } from '$lib/types/orders.js';

  // A general checkout: who took what out of stock, when and why. Read-only —
  // a checkout is a ledger event and is never edited after the fact.
  let { teamId, checkoutId }: { teamId: string; checkoutId: string } = $props();

  const query = createQuery(() => ({
    queryKey: checkoutQueryKey(teamId, checkoutId),
    queryFn: () => getCheckout(teamId, checkoutId),
  }));

  const items = $derived(query.data?.items ?? []);
  const totalQty = $derived(items.reduce((n, i) => n + i.quantity, 0));
  const reconciled = $derived(items.filter((i) => i.reconcile_to != null));
  const notDeducted = $derived(items.filter((i) => !i.stock_adjustment_id).length);

  function plural(n: number, word: string): string {
    return `${n} ${word}${n === 1 ? '' : 's'}`;
  }

  function recordedBefore(i: CheckoutLineItem): number {
    return (i.reconcile_to ?? 0) - (i.reconcile_delta ?? 0);
  }

  const columns: ColumnSpec<CheckoutLineItem>[] = [
    {
      key: 'part_mpn', header: 'Part', type: 'text',
      exportValue: (row) => partLabel({ mpn: row.part_mpn, short_description: row.part_short_description, description: row.part_description }),
    },
    { key: 'quantity', header: 'Qty', type: 'numeric', align: 'right' },
    // The entry's location now — the ledger doesn't record where stock was taken from.
    { key: 'storage_location_label', header: 'Stored in', type: 'text' },
    {
      key: 'reconcile_to', header: 'Count corrected', type: 'custom', sortable: false,
      exportValue: (row) => (row.reconcile_to == null ? '' : `${recordedBefore(row)} -> ${row.reconcile_to}`),
    },
  ];
  const source = new LocalDataSource<CheckoutLineItem>(() => items, columns);

  // The correction column only earns its width on the checkouts that made one.
  $effect(() => {
    source.setColumnHidden('reconcile_to', reconciled.length === 0);
  });
</script>

{#snippet renderPart(_value: unknown, row: CheckoutLineItem)}
  <PartCell
    partId={row.part_id}
    mpn={row.part_mpn}
    {teamId}
    manufacturer={row.part_manufacturer}
    description={row.part_mpn?.trim() ? row.part_description : (row.part_short_description ?? row.part_description)}
    lifecycle={row.part_lifecycle_status}
    imageUrl={row.part_image_url}
  />
{/snippet}

{#snippet renderQty(value: unknown, row: CheckoutLineItem)}
  <span class="tabular-nums">{value}</span>
  {#if !row.stock_adjustment_id}
    <span
      class="block text-[11px] text-muted-foreground"
      title="The team had no inventory entry for this part at the time, so no stock was deducted."
    >not deducted</span>
  {/if}
{/snippet}

{#snippet renderStorage(_value: unknown, row: CheckoutLineItem)}
  {#if row.storage_location_id}
    <ObjectRef kind="storage" id={row.storage_location_id} label={row.storage_location_label} {teamId} />
  {:else if row.inventory_entry_id}
    <span class="text-muted-foreground">—</span>
  {:else}
    <span class="text-xs text-muted-foreground">not in inventory</span>
  {/if}
{/snippet}

{#snippet renderReconcile(_value: unknown, row: CheckoutLineItem)}
  {#if row.reconcile_to != null}
    <span
      class="tabular-nums"
      title="Recorded stock was {recordedBefore(row)}; corrected to the {row.reconcile_to} counted before withdrawing {row.quantity}."
    >
      {recordedBefore(row)} → <span class="font-medium">{row.reconcile_to}</span>
      <span class="text-xs text-muted-foreground">(+{row.reconcile_delta})</span>
    </span>
  {:else}
    <span class="text-muted-foreground">—</span>
  {/if}
{/snippet}

<div class="flex flex-col h-full">
  <Topbar
    title={query.data?.label ?? 'Checkout'}
    breadcrumbs={[{ label: 'Checkouts', href: `/teams/${teamId}/checkouts` }]}
  />

  <div class="flex-1 overflow-auto p-6 space-y-6">
    {#if query.isPending}
      <div class="text-sm text-muted-foreground">Loading checkout…</div>
    {:else if query.isError}
      <div class="text-sm text-destructive">Error: {query.error.message}</div>
    {:else if query.data}
      {@const checkout = query.data}
      <MetadataCard
        title={checkout.reason?.trim() || 'Checkout'}
        description={checkout.reason?.trim() ? undefined : 'No reason was given.'}
      >
        <div class="grid grid-cols-2 gap-x-8 gap-y-1 text-sm sm:grid-cols-3">
          <div>
            <span class="text-muted-foreground">Performed:</span>
            <time class="font-medium" datetime={checkout.performed_at}>
              {new Date(checkout.performed_at).toLocaleString()}
            </time>
          </div>
          <div>
            <span class="text-muted-foreground">By:</span>
            <UserRef name={checkout.performed_by_display_name} class="font-medium" />
          </div>
          <div>
            <span class="text-muted-foreground">ID:</span>
            <span class="font-mono text-xs font-medium">{checkout.id.slice(0, 8)}</span>
          </div>
        </div>

        {#snippet footer()}
          <div class="grid grid-cols-2 sm:grid-cols-4 gap-4">
            <div>
              <p class="text-xs text-muted-foreground mb-0.5">Parts</p>
              <p class="text-2xl font-bold tabular-nums">{items.length}</p>
            </div>
            <div>
              <p class="text-xs text-muted-foreground mb-0.5">Units withdrawn</p>
              <p class="text-2xl font-bold tabular-nums">{totalQty}</p>
            </div>
            {#if reconciled.length > 0}
              <div>
                <p class="text-xs text-muted-foreground mb-0.5">Counts corrected</p>
                <p class="text-2xl font-bold tabular-nums">{reconciled.length}</p>
              </div>
            {/if}
            {#if notDeducted > 0}
              <div>
                <p class="text-xs text-muted-foreground mb-0.5">Not deducted</p>
                <p class="text-2xl font-bold tabular-nums">{notDeducted}</p>
              </div>
            {/if}
          </div>
        {/snippet}
      </MetadataCard>

      {#if reconciled.length > 0}
        <div class="rounded-md border border-warning/40 bg-warning-subtle px-4 py-3 text-sm">
          <p class="font-medium">Stock count corrected before withdrawal</p>
          <p class="mt-0.5 text-muted-foreground">
            {plural(reconciled.length, 'part')} had less stock recorded than was on the shelf. The recorded
            count was raised to what was physically counted, then the checkout was deducted from that.
          </p>
        </div>
      {/if}

      <section class="space-y-2">
        <h3 class="text-sm font-semibold text-muted-foreground uppercase tracking-wide">Items</h3>
        <DataTable
          {source}
          getRowKey={(row) => row.id}
          renderers={{
            part_mpn: renderPart,
            quantity: renderQty,
            storage_location_label: renderStorage,
            reconcile_to: renderReconcile,
          }}
          emptyMessage="This checkout has no items."
          exportFilename="checkout-{checkout.id.slice(0, 8)}.csv"
        />
      </section>
    {/if}
  </div>
</div>
