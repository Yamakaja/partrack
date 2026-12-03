<script lang="ts">
  import { createQuery } from '@tanstack/svelte-query';
  import { Tabs } from 'bits-ui';
  import { Check } from 'lucide-svelte';
  import { getPartUsage, partUsageKey, type PartBuildUsage } from '$lib/api/partUsage.js';
  import ObjectRef from '$lib/components/objectref/ObjectRef.svelte';
  import PartRef from '$lib/components/parts/PartRef.svelte';
  import PriceDisplay from '$lib/components/common/PriceDisplay.svelte';
  import { Badge } from '$lib/components/ui/badge/index.js';
  import { Checkbox } from '$lib/components/ui/checkbox/index.js';
  import { Skeleton } from '$lib/components/ui/skeleton/index.js';
  import { statusBadge } from '$lib/objectref/registry.js';
  import { linkAction } from '$lib/router/index.svelte.js';
  import { setActiveList, setListPanelOpen } from '$lib/stores/listPanel.svelte.js';

  // "Where does this team use this part?" — BOMs, orders, builds, checkouts,
  // the cart and the lists the caller can see (own + shared), one tab each. Self-contained: it owns
  // its query, and SSE invalidation (lib/cache/invalidation.ts) refreshes it
  // under the ['part-usage', teamId] prefix whenever any of those change.
  let { teamId, partId }: { teamId: string; partId: string } = $props();

  const usageQuery = createQuery(() => ({
    queryKey: partUsageKey(teamId, partId),
    queryFn: () => getPartUsage(teamId, partId),
  }));

  type Tab = 'projects' | 'orders' | 'builds' | 'checkouts' | 'cart';

  let includeSuperseded = $state(false);
  // The user's explicit pick; until they make one, the first non-empty tab.
  let picked = $state<Tab | null>(null);
  $effect(() => {
    // Navigating part → part reuses this component; start fresh.
    void partId;
    picked = null;
    includeSuperseded = false;
  });

  const usage = $derived(usageQuery.data);
  const counts = $derived.by(() => {
    const s = usage?.summary;
    return {
      projects: s?.bom_usages ?? 0,
      orders: s?.orders ?? 0,
      builds: s?.builds ?? 0,
      checkouts: s?.checkouts ?? 0,
      cart: (s?.cart ?? 0) + (s?.lists ?? 0),
    } satisfies Record<Tab, number>;
  });
  const superseded = $derived(usage?.summary.superseded_bom_usages ?? 0);

  const TABS: { id: Tab; label: string }[] = [
    { id: 'projects', label: 'Projects' },
    { id: 'orders', label: 'Orders' },
    { id: 'builds', label: 'Builds' },
    { id: 'checkouts', label: 'Checkouts' },
    { id: 'cart', label: 'Cart & lists' },
  ];

  // A part used only in superseded revisions still has somewhere to show.
  const empty = $derived(TABS.every((t) => counts[t.id] === 0) && superseded === 0);
  const firstNonEmpty = $derived<Tab>(
    TABS.find((t) => counts[t.id] > 0)?.id ?? 'projects',
  );
  const tab = $derived<Tab>(picked ?? firstNonEmpty);

  const bomRows = $derived(
    (usage?.bom_usages ?? []).filter((r) => includeSuperseded || !r.superseded),
  );

  function fmtDate(iso: string | null | undefined): string {
    if (!iso) return '—';
    return new Date(iso).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' });
  }

  function revisionHref(projectId: string, revisionId: string): string {
    return `/teams/${teamId}/projects/${projectId}/revisions/${revisionId}`;
  }

  // What a build did with this part: "5 reserved", "20 consumed", both while a
  // partial assembly is under way, or what it still needs if nothing is held.
  function buildPartText(b: PartBuildUsage): string {
    const held = [
      b.quantity_reserved > 0 ? `${b.quantity_reserved} reserved` : null,
      b.quantity_consumed > 0 ? `${b.quantity_consumed} consumed` : null,
    ].filter(Boolean);
    if (held.length > 0) return held.join(', ');
    if (b.quantity_needed > 0) return `${b.quantity_needed} needed`;
    return '—';
  }

  const CART_SOURCE: Record<string, string> = {
    manual: 'Added manually',
    bom_shortfall: 'BOM shortfall',
    inventory_maintenance: 'Below minimum stock',
  };

  function openList(id: string) {
    setActiveList(id);
    setListPanelOpen(true);
  }

  const th = 'px-3 py-2 font-semibold whitespace-nowrap';
  const td = 'px-3 py-2 whitespace-nowrap';
</script>

{#snippet countPill(n: number, active: boolean)}
  <span
    class="ml-1.5 rounded-full px-1.5 py-px text-[11px] font-medium tabular-nums {active
      ? 'bg-primary/15 text-primary'
      : 'bg-muted text-muted-foreground'}">{n}</span>
{/snippet}

{#snippet statusPill(kind: 'order' | 'build', status: string)}
  {@const sb = statusBadge(kind, status)}
  {#if sb}<Badge variant={sb.variant as any}>{sb.label}</Badge>{/if}
{/snippet}

<section class="space-y-2">
  <div class="flex items-baseline justify-between gap-4">
    <h3 class="text-sm font-semibold text-muted-foreground uppercase tracking-wide">Usage</h3>
    <span class="text-xs text-muted-foreground">This team only</span>
  </div>

  {#if usageQuery.isPending}
    <Skeleton class="h-24 w-full" />
  {:else if usageQuery.isError}
    <p class="text-sm text-destructive">Couldn't load usage: {usageQuery.error.message}</p>
  {:else if usage && empty}
    <p class="rounded-md border border-dashed border-border px-4 py-6 text-center text-sm text-muted-foreground">
      Not used anywhere in this team yet — no BOM, order, build, checkout, cart line or list of yours names this part.
    </p>
  {:else if usage}
    <Tabs.Root value={tab} onValueChange={(v) => (picked = v as Tab)}>
      <Tabs.List class="flex gap-5 overflow-x-auto border-b border-border">
        {#each TABS as t (t.id)}
          <Tabs.Trigger
            value={t.id}
            class="-mb-px inline-flex items-center whitespace-nowrap border-b-2 px-0.5 pb-2 pt-1 text-sm font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring {tab === t.id
              ? 'border-primary text-foreground'
              : 'border-transparent text-muted-foreground hover:text-foreground'}"
          >
            {t.label}{@render countPill(counts[t.id], tab === t.id)}
          </Tabs.Trigger>
        {/each}
      </Tabs.List>

      <!-- Projects ─────────────────────────────────────────────────────── -->
      <Tabs.Content value="projects" class="mt-3 space-y-2">
        {#if superseded > 0}
          <label class="inline-flex cursor-pointer items-center gap-2 text-sm text-muted-foreground">
            <Checkbox
              label="Include superseded revisions"
              checked={includeSuperseded}
              onchange={(v) => (includeSuperseded = v)}
            />
            Include superseded revisions <span class="tabular-nums">({superseded})</span>
          </label>
        {/if}
        {#if bomRows.length === 0}
          <p class="text-sm text-muted-foreground">
            Not on any project's current revision{superseded > 0 && !includeSuperseded ? ' — only on superseded ones' : ''}.
          </p>
        {:else}
          <div class="overflow-x-auto rounded-md border border-border">
            <table class="w-full text-sm">
              <thead>
                <tr class="border-b border-border text-left text-[11px] uppercase tracking-wide text-muted-foreground">
                  <th class={th}>Project</th>
                  <th class={th}>Revision</th>
                  <th class={th}>Designators</th>
                  <th class="{th} text-right">Qty / board</th>
                  <th class={th}>Role</th>
                </tr>
              </thead>
              <tbody>
                {#each bomRows as r (r.line_item_id + r.role)}
                  <tr class="border-b border-border last:border-0 {r.superseded ? 'text-muted-foreground' : ''}">
                    <td class={td}>
                      <ObjectRef kind="project" id={r.project_id} {teamId} label={r.project_name} status={r.project_status} />
                    </td>
                    <td class={td}>
                      <ObjectRef
                        kind="revision"
                        id={r.revision_id}
                        {teamId}
                        label={r.revision_label}
                        href={revisionHref(r.project_id, r.revision_id)}
                      />
                      {#if r.is_active_revision}
                        <Badge variant="success" class="ml-1.5 px-1.5 py-0 text-[10px]">active</Badge>
                      {:else if r.superseded}
                        <span class="ml-1.5 text-[11px]">superseded</span>
                      {/if}
                    </td>
                    <td class="px-3 py-2 font-mono text-xs max-w-[16rem] truncate" title={r.designators}>{r.designators}</td>
                    <td class="{td} text-right tabular-nums">{r.quantity_per_board}</td>
                    <td class={td}>
                      {#if r.role === 'primary'}
                        Primary
                      {:else}
                        Substitute #{r.substitute_rank}
                        {#if r.primary_part}
                          for <PartRef partId={r.primary_part.id} mpn={r.primary_part.mpn} fallback={r.primary_part.description} {teamId} />
                        {/if}
                      {/if}
                      {#if r.ignored}
                        <Badge variant="outline" class="ml-1.5 px-1.5 py-0 text-[10px]">ignored</Badge>
                      {/if}
                    </td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      </Tabs.Content>

      <!-- Orders ───────────────────────────────────────────────────────── -->
      <Tabs.Content value="orders" class="mt-3">
        {#if usage.orders.length === 0}
          <p class="text-sm text-muted-foreground">Never ordered by this team.</p>
        {:else}
          <div class="overflow-x-auto rounded-md border border-border">
            <table class="w-full text-sm">
              <thead>
                <tr class="border-b border-border text-left text-[11px] uppercase tracking-wide text-muted-foreground">
                  <th class={th}>Order</th>
                  <th class={th}>Distributor / SKU</th>
                  <th class={th}>Status</th>
                  <th class={th}>Placed</th>
                  <th class="{th} text-right">Received / ordered</th>
                  <th class="{th} text-right">Unit price</th>
                </tr>
              </thead>
              <tbody>
                {#each usage.orders as o (o.order_id + o.sku)}
                  <tr class="border-b border-border last:border-0">
                    <td class={td}><ObjectRef kind="order" id={o.order_id} {teamId} label={o.label} /></td>
                    <td class="{td} font-mono text-xs text-muted-foreground">{o.distributor_name} · {o.sku}</td>
                    <td class={td}>{@render statusPill('order', o.status)}</td>
                    <td class={td}>
                      {#if o.placed_at}
                        {fmtDate(o.placed_at)}
                      {:else}
                        <span class="text-muted-foreground" title="Created {fmtDate(o.created_at)}">—</span>
                      {/if}
                    </td>
                    <td class="{td} text-right tabular-nums">{o.quantity_received} / {o.quantity_ordered}</td>
                    <td class="{td} text-right tabular-nums"><PriceDisplay value={o.unit_price} decimals={4} /></td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      </Tabs.Content>

      <!-- Builds ───────────────────────────────────────────────────────── -->
      <Tabs.Content value="builds" class="mt-3">
        {#if usage.builds.length === 0}
          <p class="text-sm text-muted-foreground">No build has reserved, substituted in, or consumed this part.</p>
        {:else}
          <div class="overflow-x-auto rounded-md border border-border">
            <table class="w-full text-sm">
              <thead>
                <tr class="border-b border-border text-left text-[11px] uppercase tracking-wide text-muted-foreground">
                  <th class={th}>Build</th>
                  <th class={th}>Project · revision</th>
                  <th class={th}>Status</th>
                  <th class="{th} text-right">Boards</th>
                  <th class={th}>This part</th>
                </tr>
              </thead>
              <tbody>
                {#each usage.builds as b (b.build_id)}
                  <tr class="border-b border-border last:border-0">
                    <td class={td}>
                      <!-- Builds have no number; the date tells two builds of one revision apart. -->
                      <ObjectRef kind="build" id={b.build_id} {teamId} label={fmtDate(b.created_at)} />
                    </td>
                    <td class={td}>
                      <ObjectRef kind="project" id={b.project_id} {teamId} label={b.project_name} />
                      <span class="text-muted-foreground">·</span>
                      <ObjectRef
                        kind="revision"
                        id={b.revision_id}
                        {teamId}
                        label={b.revision_label}
                        href={revisionHref(b.project_id, b.revision_id)}
                      />
                    </td>
                    <td class={td}>{@render statusPill('build', b.status)}</td>
                    <td class="{td} text-right tabular-nums">
                      {b.assembled_quantity != null && b.assembled_quantity !== b.boards
                        ? `${b.assembled_quantity} of ${b.boards}`
                        : b.boards}
                    </td>
                    <td class="{td} tabular-nums">
                      {buildPartText(b)}
                      {#if b.as_substitute}
                        <span class="text-muted-foreground">(as substitute)</span>
                      {/if}
                    </td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      </Tabs.Content>

      <!-- Checkouts ────────────────────────────────────────────────────── -->
      <Tabs.Content value="checkouts" class="mt-3">
        {#if usage.checkouts.length === 0}
          <p class="text-sm text-muted-foreground">Never checked out ad hoc.</p>
        {:else}
          <div class="overflow-x-auto rounded-md border border-border">
            <table class="w-full text-sm">
              <thead>
                <tr class="border-b border-border text-left text-[11px] uppercase tracking-wide text-muted-foreground">
                  <th class={th}>Date</th>
                  <th class={th}>By</th>
                  <th class={th}>Reason</th>
                  <th class="{th} text-right">Qty</th>
                </tr>
              </thead>
              <tbody>
                {#each usage.checkouts as c (c.checkout_id)}
                  <tr class="border-b border-border last:border-0">
                    <td class={td}>
                      <!-- Checkouts have no detail page; the list is where they live. -->
                      <a href="/teams/{teamId}/checkouts" use:linkAction class="hover:underline" title={new Date(c.performed_at).toLocaleString()}>
                        {fmtDate(c.performed_at)}
                      </a>
                    </td>
                    <td class={td}>{c.performed_by_display_name}</td>
                    <td class="px-3 py-2 max-w-[24rem] truncate" title={c.reason ?? ''}>
                      {#if c.reason}{c.reason}{:else}<span class="text-muted-foreground">—</span>{/if}
                    </td>
                    <td class="{td} text-right tabular-nums">{c.quantity}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      </Tabs.Content>

      <!-- Cart & lists ─────────────────────────────────────────────────── -->
      <Tabs.Content value="cart" class="mt-3">
        <div class="grid gap-3 sm:grid-cols-2">
          <div class="rounded-md border border-border p-3 space-y-2">
            <div class="flex items-baseline justify-between">
              <p class="text-sm font-medium">Cart</p>
              <a href="/teams/{teamId}/cart" use:linkAction class="text-xs text-primary hover:underline">Open cart</a>
            </div>
            {#if usage.cart.length === 0}
              <p class="text-sm text-muted-foreground">Not in the cart.</p>
            {:else}
              <ul class="space-y-1.5">
                {#each usage.cart as c (c.cart_line_item_id)}
                  <li class="flex items-baseline justify-between gap-3 text-sm">
                    <span>
                      <span class="font-semibold tabular-nums">{c.quantity}</span> pending
                      <span class="text-xs text-muted-foreground">· {CART_SOURCE[c.source] ?? c.source}</span>
                    </span>
                    <span class="font-mono text-xs text-muted-foreground truncate">
                      {c.distributor_name && c.sku ? `${c.distributor_name} · ${c.sku}` : 'listing chosen at checkout'}
                    </span>
                  </li>
                {/each}
              </ul>
            {/if}
          </div>

          <div class="rounded-md border border-border p-3 space-y-2">
            <div class="flex items-baseline justify-between">
              <p class="text-sm font-medium">Lists</p>
              <a href="/teams/{teamId}/lists" use:linkAction class="text-xs text-primary hover:underline">All lists</a>
            </div>
            {#if usage.lists.length === 0}
              <p class="text-sm text-muted-foreground">Not on any of your lists or the team's shared lists.</p>
            {:else}
              <ul class="space-y-1.5">
                {#each usage.lists as l (l.collection_id)}
                  <li class="flex items-baseline justify-between gap-3 text-sm {l.archived ? 'opacity-60' : ''}">
                    <span class="min-w-0 truncate">
                      <button type="button" class="font-medium hover:underline" onclick={() => openList(l.collection_id)}>
                        {l.name || 'Untitled list'}
                      </button>
                      {#if l.archived}<span class="ml-1 text-xs text-muted-foreground">archived</span>{/if}
                      {#if !l.is_owner}<span class="ml-1 text-xs text-muted-foreground">shared by {l.owner_name}</span>{:else if l.shared}<span class="ml-1 text-xs text-muted-foreground">shared</span>{/if}
                    </span>
                    <span class="flex shrink-0 items-center gap-2 text-xs text-muted-foreground">
                      <span class="tabular-nums">{l.quantity != null ? `× ${l.quantity}` : 'no qty'}</span>
                      {#if l.checked}
                        <span class="inline-flex items-center gap-0.5 text-success" title="Checked {fmtDate(l.checked_at)}">
                          <Check class="h-3 w-3" /> checked
                        </span>
                      {/if}
                    </span>
                  </li>
                {/each}
              </ul>
            {/if}
          </div>
        </div>
      </Tabs.Content>
    </Tabs.Root>
  {/if}
</section>
