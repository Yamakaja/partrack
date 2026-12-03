import { request } from './client.js';

// Part collections ("Lists"): bags of parts within a team, private to their
// owner unless shared with the team (one switch, owner-controlled).

/** Ownership and sharing facts every list representation carries. */
export interface CollectionSharing {
  /** Shared with the whole team (any member may tick and edit items). */
  shared: boolean;
  owner_id: string;
  owner_name: string;
  /** The acting user owns the list. */
  is_owner: boolean;
  /**
   * May rename, archive, share/unshare and delete: the owner, or a global
   * admin on a shared list.
   */
  can_manage: boolean;
}

/**
 * The acting user's own organisation state for a list — per user, never
 * another's. Lists come back ordered by it: pinned first, then by your last
 * use, then by updated_at.
 */
export interface CollectionUserState {
  /** You starred the list (it sorts into the "Pinned" group). */
  pinned: boolean;
  /** When you last opened or worked the list; null = never. */
  last_opened_at: string | null;
  /** last_opened_at !== null — false collapses a teammate's list you never looked at. */
  opened_by_me: boolean;
}

export interface PartCollectionSummary extends CollectionSharing, CollectionUserState {
  id: string;
  name: string;
  archived: boolean;
  collect_capture_qty: boolean | null;
  created_at: string;
  updated_at: string;
  item_count: number;
  total_quantity: number;
  unquantified_count: number;
  checked_count: number;
}

export interface CollectionItem {
  id: string;
  part_id: string;
  quantity: number | null;
  note: string | null;
  mpn: string | null;
  manufacturer: string | null;
  description: string;
  lifecycle_status: string;
  image_url: string | null;
  /** Available (free) stock = on hand − reservations; null when not tracked. */
  available_qty: number | null;
  /**
   * Selection state — null when unchecked. Persisted rather than held in the
   * client, because the phone's pick mode writes it from another device.
   */
  checked_at: string | null;
  /** Who ticked the row (null when unchecked or unknown). */
  checked_by: string | null;
  checked_by_name: string | null;
}

export interface CollectionDetail extends CollectionSharing, CollectionUserState {
  id: string;
  name: string;
  archived: boolean;
  collect_capture_qty: boolean | null;
  created_at: string;
  updated_at: string;
  items: CollectionItem[];
}

export function listCollections(teamId: string, includeArchived = false) {
  const suffix = includeArchived ? '?archived=true' : '';
  return request<{ collections: PartCollectionSummary[] }>(
    'GET', `/api/v1/teams/${teamId}/collections${suffix}`,
  );
}

/** Blank name gets a server auto-name; `shared` shares it with the team at once. */
export function createCollection(teamId: string, name = '', shared = false) {
  return request<PartCollectionSummary>('POST', `/api/v1/teams/${teamId}/collections`, { name, shared });
}

export function getCollection(teamId: string, collectionId: string) {
  return request<CollectionDetail>('GET', `/api/v1/teams/${teamId}/collections/${collectionId}`);
}

export function updateCollection(
  teamId: string,
  collectionId: string,
  body: { name?: string; archived?: boolean; shared?: boolean; collect_capture_qty?: boolean },
) {
  return request<PartCollectionSummary>('PATCH', `/api/v1/teams/${teamId}/collections/${collectionId}`, body);
}

export function deleteCollection(teamId: string, collectionId: string) {
  return request<void>('DELETE', `/api/v1/teams/${teamId}/collections/${collectionId}`);
}

export function addCollectionItem(
  teamId: string,
  collectionId: string,
  body: { part_id: string; quantity?: number | null; note?: string | null },
) {
  return request<{ id: string; part_id: string; quantity: number | null; note: string | null }>(
    'POST', `/api/v1/teams/${teamId}/collections/${collectionId}/items`, body,
  );
}

export function bulkAddCollectionItems(
  teamId: string,
  collectionId: string,
  items: { part_id: string; quantity?: number | null; note?: string | null }[],
) {
  return request<{ added: number }>(
    'POST', `/api/v1/teams/${teamId}/collections/${collectionId}/items/bulk`, { items },
  );
}

export interface CollectionItemEcho {
  id: string;
  part_id: string;
  quantity: number | null;
  note: string | null;
  checked_at: string | null;
  checked_by: string | null;
}

// quantity/note use set-if-present semantics: pass null to clear, omit to leave.
// `checked` is a plain bool — the selection has no third state.
export function updateCollectionItem(
  teamId: string,
  collectionId: string,
  itemId: string,
  body: { quantity?: number | null; note?: string | null; checked?: boolean },
) {
  return request<CollectionItemEcho>(
    'PATCH', `/api/v1/teams/${teamId}/collections/${collectionId}/items/${itemId}`, body,
  );
}

/**
 * The list's selection ops. 'all' | 'none' | 'invert' sweep the whole list;
 * 'set' writes `checked` to `item_ids` only (row toggles, shift-click ranges).
 */
export function setCollectionItemsChecked(
  teamId: string,
  collectionId: string,
  body: { op: 'all' | 'none' | 'invert' | 'set'; item_ids?: string[]; checked?: boolean },
) {
  return request<{ item_count: number; checked_count: number }>(
    'POST', `/api/v1/teams/${teamId}/collections/${collectionId}/items/checked`, body,
  );
}

export function removeCollectionItem(teamId: string, collectionId: string, itemId: string) {
  return request<void>('DELETE', `/api/v1/teams/${teamId}/collections/${collectionId}/items/${itemId}`);
}

// Omit itemIds to empty the list; pass them to delete just those rows.
export function clearCollectionItems(teamId: string, collectionId: string, itemIds?: string[]) {
  return request<{ removed: number }>(
    'DELETE', `/api/v1/teams/${teamId}/collections/${collectionId}/items`,
    itemIds ? { item_ids: itemIds } : undefined,
  );
}

// Adds every part matching the current parts-search filters (across all pages)
// to the collection as bare membership. `query` is the same serialized filter
// string the parts table builds for its bulk refresh actions.
export function addSearchResultsToCollection(teamId: string, collectionId: string, query: string) {
  return request<{ added: number; matched: number }>(
    'POST',
    `/api/v1/teams/${teamId}/collections/${collectionId}/items/from-search${query ? `?${query}` : ''}`,
  );
}

/** Pin (star) or unpin a list for yourself; any list you can see. */
export function setCollectionPinned(teamId: string, collectionId: string, pinned: boolean) {
  return request<{ id: string; pinned: boolean }>(
    pinned ? 'PUT' : 'DELETE', `/api/v1/teams/${teamId}/collections/${collectionId}/pin`,
  );
}

/** Record that you opened the list (panel switch, link, Manage lists). */
export function markCollectionOpened(teamId: string, collectionId: string) {
  return request<{ id: string; last_opened_at: string }>(
    'POST', `/api/v1/teams/${teamId}/collections/${collectionId}/opened`,
  );
}

/** The list's stable, shareable app URL — opens it in the floating panel. */
export function collectionLink(teamId: string, collectionId: string): string {
  return `${window.location.origin}/teams/${teamId}/lists/${collectionId}`;
}
