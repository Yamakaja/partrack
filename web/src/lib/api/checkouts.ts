import { request, qs } from './client.js';
import type { CheckoutCreated, CheckoutDetail, CheckoutListItem } from '$lib/types/orders.js';
import type { PaginatedResponse } from '$lib/types/common.js';

export function listCheckouts(teamId: string, params: { limit?: number; offset?: number } = {}) {
  return request<PaginatedResponse<CheckoutListItem>>('GET', `/api/v1/teams/${teamId}/checkouts?${qs(params)}`);
}

export interface InsufficientCheckoutItem {
  inventory_entry_id: string;
  part_id: string;
  part_mpn: string | null;
  quantity_on_hand: number;
  quantity_requested: number;
}

// Items may reference either an inventory entry or (fallback) a bare part id —
// the server resolves part_id to the team's inventory entry when one exists.
export function createCheckout(teamId: string, body: {
  reason?: string;
  items: { inventory_entry_id?: string; part_id?: string; quantity: number; reconcile_to?: number }[];
}) {
  return request<CheckoutCreated>('POST', `/api/v1/teams/${teamId}/checkouts`, body);
}

export function getCheckout(teamId: string, checkoutId: string) {
  return request<CheckoutDetail>('GET', `/api/v1/teams/${teamId}/checkouts/${checkoutId}`);
}

/**
 * Query key for one checkout. Shared by the detail page and the hover card, so
 * hovering warms navigation; it sits under ['checkouts', teamId], so the
 * checkout_changed SSE invalidation reaches it.
 */
export function checkoutQueryKey(teamId: string, checkoutId: string) {
  return ['checkouts', teamId, 'detail', checkoutId] as const;
}
