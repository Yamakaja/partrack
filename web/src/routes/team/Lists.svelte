<script lang="ts">
  import { createQuery, useQueryClient } from '@tanstack/svelte-query';
  import { Plus, Users } from 'lucide-svelte';
  import Topbar from '$lib/components/layout/Topbar.svelte';
  import { Button } from '$lib/components/ui/button/index.js';
  import { Badge } from '$lib/components/ui/badge/index.js';
  import EmptyState from '$lib/components/common/EmptyState.svelte';
  import ConfirmDialog from '$lib/components/common/ConfirmDialog.svelte';
  import UserRef from '$lib/components/objectref/UserRef.svelte';
  import {
    listCollections, createCollection, updateCollection, deleteCollection,
    type PartCollectionSummary,
  } from '$lib/api/collections.js';
  import { setActiveList, setListPanelOpen } from '$lib/stores/listPanel.svelte.js';
  import { pushToast } from '$lib/stores/toasts.svelte.js';

  // Management surface for lists — browse (incl. archived), share, unarchive,
  // delete. Day-to-day list work happens in the floating panel; this page
  // exists so archived lists stay reachable and sharing is visible at a glance.
  //
  // Two sections: your own lists (private or shared), then teammates' lists
  // they have shared with the team. Organizing beyond that split is a separate,
  // later question.
  let { teamId }: { teamId: string } = $props();

  const qc = useQueryClient();

  const query = createQuery(() => ({
    queryKey: ['collections', teamId, 'all'],
    queryFn: () => listCollections(teamId, true),
    enabled: !!teamId,
  }));
  const lists = $derived(query.data?.collections ?? []);
  const myLists = $derived(lists.filter((c) => c.is_owner));
  const teamLists = $derived(lists.filter((c) => !c.is_owner));

  let deleteTarget = $state<PartCollectionSummary | null>(null);
  let deleteConfirmOpen = $state(false);

  function invalidate() {
    qc.invalidateQueries({ queryKey: ['collections', teamId] });
  }

  function toastError(err: unknown) {
    pushToast('error', err instanceof Error ? err.message : 'Something went wrong');
  }

  async function newList() {
    const c = await createCollection(teamId);
    setActiveList(c.id);
    setListPanelOpen(true);
    invalidate();
  }

  function openInPanel(c: PartCollectionSummary) {
    setActiveList(c.id);
    setListPanelOpen(true);
  }

  async function setArchived(c: PartCollectionSummary, archived: boolean) {
    try {
      await updateCollection(teamId, c.id, { archived });
      invalidate();
    } catch (err) {
      toastError(err);
    }
  }

  async function setShared(c: PartCollectionSummary, shared: boolean) {
    try {
      await updateCollection(teamId, c.id, { shared });
      invalidate();
    } catch (err) {
      toastError(err);
    }
  }

  async function confirmDelete() {
    if (!deleteTarget) return;
    try {
      await deleteCollection(teamId, deleteTarget.id);
      invalidate();
    } catch (err) {
      toastError(err);
    } finally {
      deleteTarget = null;
    }
  }

  function fmtDate(iso: string): string {
    return new Date(iso).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' });
  }
</script>

{#snippet listTable(rows: PartCollectionSummary[], showOwner: boolean)}
  <table class="w-full text-sm">
    <thead>
      <tr class="border-b border-border text-left text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
        <th class="px-3 py-2">Name</th>
        {#if showOwner}<th class="px-3 py-2">Owner</th>{/if}
        <th class="px-3 py-2 text-right">Parts</th>
        <th class="px-3 py-2 text-right">Checked</th>
        <th class="px-3 py-2 text-right">Pieces</th>
        <th class="px-3 py-2">Updated</th>
        <th class="px-3 py-2"></th>
      </tr>
    </thead>
    <tbody>
      {#each rows as c (c.id)}
        <tr class="border-b border-border {c.archived ? 'opacity-60' : ''}">
          <td class="px-3 py-2">
            <button class="font-medium hover:underline" onclick={() => openInPanel(c)}>{c.name}</button>
            {#if c.shared && c.is_owner}
              <Badge variant="outline" class="ml-2 gap-1"><Users class="h-3 w-3" /> shared</Badge>
            {/if}
            {#if c.archived}
              <Badge variant="outline" class="ml-2">archived</Badge>
            {/if}
          </td>
          {#if showOwner}
            <td class="px-3 py-2"><UserRef name={c.owner_name} seed={c.owner_id} /></td>
          {/if}
          <td class="px-3 py-2 text-right tabular-nums">{c.item_count}</td>
          <!-- Checked rows are a persisted selection, so this is real
               progress: what a phone pick run has ticked off so far. -->
          <td class="px-3 py-2 text-right tabular-nums">
            {#if c.checked_count > 0}
              {c.checked_count}/{c.item_count}
            {:else}
              <span class="text-muted-foreground">—</span>
            {/if}
          </td>
          <td class="px-3 py-2 text-right tabular-nums">
            {c.total_quantity > 0 ? c.total_quantity.toLocaleString() : '—'}
            {#if c.unquantified_count > 0}
              <span class="ml-1 text-[11px] text-warning">({c.unquantified_count} w/o qty)</span>
            {/if}
          </td>
          <td class="px-3 py-2 text-muted-foreground">{fmtDate(c.updated_at)}</td>
          <td class="px-3 py-2 text-right whitespace-nowrap">
            <!-- Owner verbs only; a teammate's shared list is worked in the
                 panel, not managed from here. -->
            {#if c.can_manage}
              <Button variant="outline" size="sm" onclick={() => setShared(c, !c.shared)}>
                {c.shared ? 'Stop sharing' : 'Share with team'}
              </Button>
              {#if c.archived}
                <Button variant="outline" size="sm" class="ml-1" onclick={() => setArchived(c, false)}>Unarchive</Button>
              {:else}
                <Button
                  variant="outline" size="sm" class="ml-1"
                  title={c.shared ? 'Archiving also stops sharing this list with the team' : undefined}
                  onclick={() => setArchived(c, true)}
                >Archive</Button>
              {/if}
              <Button
                variant="outline" size="sm" class="ml-1 text-destructive"
                onclick={() => { deleteTarget = c; deleteConfirmOpen = true; }}
              >
                Delete
              </Button>
            {/if}
          </td>
        </tr>
      {/each}
    </tbody>
  </table>
{/snippet}

<div class="flex flex-col h-full">
  <Topbar title="Lists">
    {#snippet actions()}
      <Button size="sm" onclick={newList}>
        <Plus class="h-4 w-4 mr-1" /> New List
      </Button>
    {/snippet}
  </Topbar>

  <div class="flex-1 overflow-auto p-6 space-y-6">
    {#if query.isPending}
      <p class="text-sm text-muted-foreground">Loading…</p>
    {:else if lists.length === 0}
      <EmptyState
        title="No lists yet"
        description="A list is a scratchpad of parts — jot down a pile on your bench, then check it out or add it to the cart. Lists are private until you share them with the team."
      >
        {#snippet action()}
          <Button size="sm" onclick={newList}>
            <Plus class="h-4 w-4 mr-1" /> New List
          </Button>
        {/snippet}
      </EmptyState>
    {:else}
      <section class="space-y-2">
        <h3 class="text-sm font-semibold text-muted-foreground uppercase tracking-wide">My lists</h3>
        {#if myLists.length === 0}
          <p class="text-sm text-muted-foreground">You have no lists of your own yet.</p>
        {:else}
          {@render listTable(myLists, false)}
        {/if}
      </section>

      {#if teamLists.length > 0}
        <section class="space-y-2">
          <h3 class="text-sm font-semibold text-muted-foreground uppercase tracking-wide">Shared with team</h3>
          <p class="text-xs text-muted-foreground">
            Teammates’ lists. Anyone on the team can tick rows and edit items; only the owner can rename, archive, unshare or delete.
          </p>
          {@render listTable(teamLists, true)}
        </section>
      {/if}
    {/if}
  </div>
</div>

<ConfirmDialog
  bind:open={deleteConfirmOpen}
  title="Delete this list?"
  description={`“${deleteTarget?.name ?? ''}” and its rows are removed permanently. Parts and stock are not affected.${deleteTarget?.shared
    ? ' It is shared, so it disappears for the whole team.'
    : ''}`}
  confirmLabel="Delete"
  destructive
  onconfirm={confirmDelete}
/>
