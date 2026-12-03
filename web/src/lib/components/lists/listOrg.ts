import type { QueryClient } from '@tanstack/svelte-query';
import {
  markCollectionOpened, setCollectionPinned, type PartCollectionSummary,
} from '$lib/api/collections.js';
import { setActiveList, setListPanelOpen } from '$lib/stores/listPanel.svelte.js';
import { pushToast } from '$lib/stores/toasts.svelte.js';

// List organisation shared by the panel switcher and the Manage lists page:
// search, the per-user groups (pinned / mine / shared / never-opened shared),
// pin toggling, and activating a list. Ordering itself is the server's (pinned,
// then your last use, then updated_at); these helpers only partition it, so
// every group keeps that order.

/** Case-insensitive match on the list's name or its owner's name. */
export function filterLists<T extends PartCollectionSummary>(lists: T[], q: string): T[] {
  const needle = q.trim().toLowerCase();
  if (!needle) return lists;
  return lists.filter((l) =>
    l.name.toLowerCase().includes(needle) || (!l.is_owner && l.owner_name.toLowerCase().includes(needle)));
}

export interface ListGroups<T> {
  pinned: T[];
  mine: T[];
  /** Teammates' shared lists you have opened before. */
  shared: T[];
  /** Teammates' shared lists you have never opened — collapsed by default. */
  otherShared: T[];
}

/**
 * Partitions server-ordered lists into the switcher's groups. With
 * `pinnedGroup` false (the Manage lists page, which keeps the owner split),
 * pinned lists stay in their own/shared group — still first, by server order.
 */
export function groupLists<T extends PartCollectionSummary>(lists: T[], pinnedGroup = true): ListGroups<T> {
  const g: ListGroups<T> = { pinned: [], mine: [], shared: [], otherShared: [] };
  for (const l of lists) {
    if (pinnedGroup && l.pinned) g.pinned.push(l);
    else if (l.is_owner) g.mine.push(l);
    else if (l.opened_by_me || l.pinned) g.shared.push(l);
    else g.otherShared.push(l);
  }
  return g;
}

/**
 * Makes a list the panel's active list as a user action, and records the open
 * (ordering is per user, so the caller's own listing is refetched after).
 */
export function activateList(qc: QueryClient, teamId: string, id: string, expand = false): void {
  setActiveList(id);
  if (expand) setListPanelOpen(true);
  markCollectionOpened(teamId, id)
    .then(() => qc.invalidateQueries({ queryKey: ['collections', teamId] }))
    .catch(() => {});
}

/** Pin / unpin for the acting user, then refetch their (re-ordered) lists. */
export async function togglePinned(qc: QueryClient, teamId: string, list: { id: string; pinned: boolean }): Promise<void> {
  try {
    await setCollectionPinned(teamId, list.id, !list.pinned);
    qc.invalidateQueries({ queryKey: ['collections', teamId] });
    qc.invalidateQueries({ queryKey: ['collection', teamId, list.id] });
  } catch (err) {
    pushToast('error', err instanceof Error ? err.message : 'Could not update the pin');
  }
}
