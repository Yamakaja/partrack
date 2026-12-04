<script lang="ts">
  import { untrack } from 'svelte';
  import { createQuery, useQueryClient } from '@tanstack/svelte-query';
  import { ChevronDown, ChevronRight, Link as LinkIcon, Plus, Star, TriangleAlert, Users } from 'lucide-svelte';
  import Topbar from '$lib/components/layout/Topbar.svelte';
  import { Button } from '$lib/components/ui/button/index.js';
  import { Badge } from '$lib/components/ui/badge/index.js';
  import EmptyState from '$lib/components/common/EmptyState.svelte';
  import ConfirmDialog from '$lib/components/common/ConfirmDialog.svelte';
  import SearchInput from '$lib/components/common/SearchInput.svelte';
  import UserRef from '$lib/components/objectref/UserRef.svelte';
  import CopyListLinkDialog, { copyListLink, type LinkableList } from '$lib/components/lists/CopyListLinkDialog.svelte';
  import { filterLists, groupLists, activateList, togglePinned } from '$lib/components/lists/listOrg.js';
  import {
    listCollections, createCollection, updateCollection, deleteCollection, getCollection,
    type PartCollectionSummary, type CollectionDetail,
  } from '$lib/api/collections.js';
  import { ApiError } from '$lib/api/client.js';
  import { navigate } from '$lib/router/index.svelte.js';
  import { authStore } from '$lib/stores/auth.svelte.js';
  import { listPanelStore, setActiveList, setListPanelOpen } from '$lib/stores/listPanel.svelte.js';
  import { pushToast } from '$lib/stores/toasts.svelte.js';
  import { hasMinRole } from '$lib/utils/roles.js';

  // Management surface for lists — browse (incl. archived), search, pin,
  // share, copy a link, unarchive, delete. Day-to-day list work happens in the
  // floating panel; this page exists so archived lists stay reachable and
  // sharing is visible at a glance.
  //
  // It is also where a list link lands: /teams/:teamId/lists/:listId opens the
  // list in the floating panel (expanded) and settles on this page, or explains
  // why it can't (not shared with you, gone, another team).
  //
  // Two sections: your own lists (private or shared), then teammates' lists
  // they have shared with the team. Both follow your order — pinned first,
  // then the lists you used most recently; teammates' lists you have never
  // opened fold under "Other shared lists".
  let { teamId, listId }: { teamId: string; listId?: string } = $props();

  const qc = useQueryClient();

  const membership = $derived(authStore.memberships.find((m) => m.team_id === teamId) ?? null);
  const canUseLists = $derived(!!membership && hasMinRole(membership.role, 'member'));

  const query = createQuery(() => ({
    queryKey: ['collections', teamId, 'all'],
    queryFn: () => listCollections(teamId, true),
    enabled: !!teamId && canUseLists,
  }));
  const lists = $derived(query.data?.collections ?? []);

  let search = $state('');
  let showOtherShared = $state(false);
  const searching = $derived(search.trim() !== '');
  const filtered = $derived(filterLists(lists, search));
  const groups = $derived(groupLists(filtered, false));

  let deleteTarget = $state<PartCollectionSummary | null>(null);
  let deleteConfirmOpen = $state(false);
  let linkPromptOpen = $state(false);
  let linkPromptList = $state<LinkableList | null>(null);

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
    // Archived lists aren't in the panel's switcher; restore first.
    if (c.archived) {
      pushToast('info', 'Unarchive the list to work on it in the panel.');
      return;
    }
    activateList(qc, teamId, c.id, true);
  }

  function copyLink(c: PartCollectionSummary) {
    copyListLink(teamId, c, (l) => { linkPromptList = l; linkPromptOpen = true; });
  }

  async function setArchived(c: { id: string }, archived: boolean) {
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

  // ── List links ────────────────────────────────────────────────────────────
  // The link is only an id: whether it opens is decided by the same GET the
  // panel uses, so a private, deleted or other-team list is a 404 here exactly
  // as everywhere else — never a half-broken panel.
  type LinkState =
    | { kind: 'idle' }
    | { kind: 'loading' }
    | { kind: 'unavailable' }
    | { kind: 'not_member' }
    | { kind: 'no_access' }
    | { kind: 'archived'; list: CollectionDetail }
    | { kind: 'error'; message: string };
  let linkState = $state<LinkState>({ kind: 'idle' });
  // Set once the list is known to be visible; opened once the panel has
  // switched to the link's team (it reloads its per-team state on a switch,
  // which would otherwise overwrite the active list we set).
  let pendingOpen = $state<string | null>(null);

  $effect(() => {
    const id = listId;
    const tid = teamId;
    if (!id || !tid) return;
    untrack(() => void resolveLink(tid, id));
  });

  async function resolveLink(tid: string, id: string) {
    if (!authStore.memberships.some((m) => m.team_id === tid)) {
      linkState = { kind: 'not_member' };
      return;
    }
    if (!canUseLists) {
      linkState = { kind: 'no_access' };
      return;
    }
    linkState = { kind: 'loading' };
    try {
      const list = await getCollection(tid, id);
      if (list.archived) {
        // Only the owner can see an archived list (archiving unshares it).
        linkState = { kind: 'archived', list };
        return;
      }
      // Fresh listing first, so the panel's "is the active list still
      // there?" check sees this one (it may have been shared moments ago).
      await qc.fetchQuery({
        queryKey: ['collections', tid],
        queryFn: () => listCollections(tid),
        staleTime: 0,
      });
      pendingOpen = id;
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) linkState = { kind: 'unavailable' };
      else if (err instanceof ApiError && err.status === 403) linkState = { kind: 'no_access' };
      else linkState = { kind: 'error', message: err instanceof Error ? err.message : 'Something went wrong' };
    }
  }

  $effect(() => {
    const id = pendingOpen;
    if (!id || listPanelStore.teamId !== teamId) return;
    untrack(() => {
      pendingOpen = null;
      linkState = { kind: 'idle' };
      activateList(qc, teamId, id, true);
      // Settle on the plain lists page; the panel now holds the list.
      navigate(`/teams/${teamId}/lists`, true);
    });
  });

  async function restoreAndOpen(list: CollectionDetail) {
    await setArchived(list, false);
    linkState = { kind: 'idle' };
    await resolveLink(teamId, list.id);
  }

  function dismissLink() {
    linkState = { kind: 'idle' };
    navigate(`/teams/${teamId}/lists`, true);
  }
</script>

{#snippet listTable(rows: PartCollectionSummary[], showOwner: boolean)}
  <table class="w-full text-sm">
    <thead>
      <tr class="border-b border-border text-left text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
        <th class="w-8 px-2 py-2"><span class="sr-only">Pinned</span></th>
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
          <td class="px-2 py-2">
            <!-- Your own star: pinned lists sort first here and in the panel. -->
            <button
              onclick={() => void togglePinned(qc, teamId, c)}
              title={c.pinned ? 'Unpin' : 'Pin to the top'}
              aria-label={c.pinned ? `Unpin ${c.name}` : `Pin ${c.name}`}
              aria-pressed={c.pinned}
              class="rounded p-1 hover:bg-accent"
            >
              <Star class="h-4 w-4 {c.pinned ? 'fill-yellow-400 text-yellow-400' : 'text-muted-foreground/60'}" />
            </button>
          </td>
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
          <td class="px-3 py-2 whitespace-nowrap">
            <div class="flex items-center justify-end gap-1">
              <Button variant="outline" size="sm" title="Copy a link that opens this list" onclick={() => copyLink(c)}>
                <LinkIcon class="h-3.5 w-3.5" /> Copy link
              </Button>
              <!-- Owner verbs only; a teammate's shared list is worked in the
                   panel, not managed from here. -->
              {#if c.can_manage}
                <Button variant="outline" size="sm" onclick={() => setShared(c, !c.shared)}>
                  {c.shared ? 'Stop sharing' : 'Share with team'}
                </Button>
                {#if c.archived}
                  <Button variant="outline" size="sm" onclick={() => setArchived(c, false)}>Unarchive</Button>
                {:else}
                  <Button
                    variant="outline" size="sm"
                    title={c.shared ? 'Archiving also stops sharing this list with the team' : undefined}
                    onclick={() => setArchived(c, true)}
                  >Archive</Button>
                {/if}
                <Button
                  variant="outline" size="sm" class="text-destructive"
                  onclick={() => { deleteTarget = c; deleteConfirmOpen = true; }}
                >
                  Delete
                </Button>
              {/if}
            </div>
          </td>
        </tr>
      {/each}
    </tbody>
  </table>
{/snippet}

<div class="flex flex-col h-full">
  <Topbar title="Lists">
    {#snippet actions()}
      {#if canUseLists}
        <Button size="sm" onclick={newList}>
          <Plus class="h-4 w-4 mr-1" /> New List
        </Button>
      {/if}
    {/snippet}
  </Topbar>

  <div class="flex-1 overflow-auto p-6 space-y-6">
    {#if linkState.kind !== 'idle'}
      <div class="flex items-start gap-3 rounded-lg border border-border bg-card p-4 text-sm" role="status">
        {#if linkState.kind === 'loading'}
          <p class="text-muted-foreground">Opening the list…</p>
        {:else}
          <TriangleAlert class="mt-0.5 h-4 w-4 shrink-0 text-warning" />
          <div class="min-w-0 flex-1 space-y-1">
            {#if linkState.kind === 'unavailable'}
              <p class="font-medium">This list isn’t shared with you</p>
              <p class="text-muted-foreground">
                The link points to a list you can’t open — it may be private to its owner, archived, or deleted.
                Ask the owner to share it with the team.
              </p>
            {:else if linkState.kind === 'not_member'}
              <p class="font-medium">This list belongs to a team you’re not in</p>
              <p class="text-muted-foreground">Ask a team admin to add you, then open the link again.</p>
            {:else if linkState.kind === 'no_access'}
              <p class="font-medium">Lists need the member role</p>
              <p class="text-muted-foreground">Viewers can’t open lists in this team.</p>
            {:else if linkState.kind === 'archived'}
              <p class="font-medium">“{linkState.list.name}” is archived</p>
              <p class="text-muted-foreground">Restore it to work on it in the list panel.</p>
              <div class="pt-1">
                <Button size="sm" onclick={() => linkState.kind === 'archived' && void restoreAndOpen(linkState.list)}>
                  Unarchive and open
                </Button>
              </div>
            {:else if linkState.kind === 'error'}
              <p class="font-medium">Couldn’t open the list</p>
              <p class="text-muted-foreground">{linkState.message}</p>
            {/if}
          </div>
          <Button variant="ghost" size="sm" onclick={dismissLink}>Dismiss</Button>
        {/if}
      </div>
    {/if}

    {#if !canUseLists}
      {#if linkState.kind === 'idle'}
        <p class="text-sm text-muted-foreground">Lists are available to team members.</p>
      {/if}
    {:else if query.isPending}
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
      <SearchInput bind:value={search} placeholder="Find a list by name or owner…" class="max-w-sm" />

      {#if searching && filtered.length === 0}
        <p class="text-sm text-muted-foreground">No lists match “{search.trim()}”.</p>
      {:else}
        <section class="space-y-2">
          <h3 class="text-sm font-semibold text-muted-foreground uppercase tracking-wide">My lists</h3>
          {#if groups.mine.length === 0}
            <p class="text-sm text-muted-foreground">
              {searching ? 'None of your lists match.' : 'You have no lists of your own yet.'}
            </p>
          {:else}
            {@render listTable(groups.mine, false)}
          {/if}
        </section>

        {#if groups.shared.length > 0 || groups.otherShared.length > 0}
          <section class="space-y-2">
            <h3 class="text-sm font-semibold text-muted-foreground uppercase tracking-wide">Shared with team</h3>
            <p class="text-xs text-muted-foreground">
              Teammates’ lists. Anyone on the team can tick rows and edit items; only the owner can rename, archive, unshare or delete.
            </p>
            {#if groups.shared.length > 0}
              {@render listTable(groups.shared, true)}
            {/if}
            {#if groups.otherShared.length > 0}
              {#if searching || showOtherShared}
                {#if !searching}
                  <button
                    onclick={() => (showOtherShared = false)}
                    class="flex items-center gap-1 text-xs font-medium text-muted-foreground hover:text-foreground"
                  >
                    <ChevronDown class="h-3.5 w-3.5" /> Other shared lists ({groups.otherShared.length})
                  </button>
                {/if}
                {@render listTable(groups.otherShared, true)}
              {:else}
                <button
                  onclick={() => (showOtherShared = true)}
                  class="flex items-center gap-1 text-xs font-medium text-muted-foreground hover:text-foreground"
                  title="Lists teammates shared that you haven’t opened yet"
                >
                  <ChevronRight class="h-3.5 w-3.5" /> Other shared lists ({groups.otherShared.length})
                </button>
              {/if}
            {/if}
          </section>
        {/if}
      {/if}
    {/if}
  </div>
</div>

<CopyListLinkDialog
  bind:open={linkPromptOpen}
  {teamId}
  list={linkPromptList}
  onshared={invalidate}
/>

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
