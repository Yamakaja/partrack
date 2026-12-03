import { request } from './client.js';

// Everywhere one team uses one part — GET /teams/{teamId}/parts/{partId}/usage.
// Mirrors apitypes.PartUsage (internal/apitypes/apitypes.go). Every section is
// always present; an unused part returns empty arrays and zero counts.

export interface PartUsageSummary {
  /** BOM rows on each project's current revision (superseded = false). */
  bom_usages: number;
  superseded_bom_usages: number;
  orders: number;
  builds: number;
  checkouts: number;
  cart: number;
  lists: number;
}

export interface PartBOMUsage {
  project_id: string;
  project_name: string;
  project_status: string;
  revision_id: string;
  revision_label: string;
  is_active_revision: boolean;
  /** The project has an active revision and this is not it. */
  superseded: boolean;
  line_item_id: string;
  designators: string;
  quantity_per_board: number;
  ignored: boolean;
  role: 'primary' | 'substitute';
  /** 1-based rank among the line's substitutes; null on a primary use. */
  substitute_rank: number | null;
  /** The line's resolved part a substitute stands in for; null on a primary use. */
  primary_part: { id: string; mpn: string | null; description: string | null } | null;
}

export interface PartOrderUsage {
  order_id: string;
  label: string;
  status: string;
  distributor_name: string;
  sku: string;
  packaging_type: string;
  created_at: string;
  /** When the distributor order reference was linked; null until placed. */
  placed_at: string | null;
  quantity_ordered: number;
  quantity_received: number;
  unit_price: string | null;
}

export interface PartBuildUsage {
  build_id: string;
  label: string;
  status: string;
  project_id: string;
  project_name: string;
  revision_id: string;
  revision_label: string;
  boards: number;
  assembled_quantity: number | null;
  created_at: string;
  assembled_at: string | null;
  quantity_needed: number;
  quantity_reserved: number;
  quantity_consumed: number;
  as_substitute: boolean;
}

export interface PartCheckoutUsage {
  checkout_id: string;
  performed_at: string;
  performed_by_display_name: string;
  reason: string | null;
  quantity: number;
}

export interface PartCartUsage {
  cart_line_item_id: string;
  quantity: number;
  source: 'bom_shortfall' | 'inventory_maintenance' | 'manual' | string;
  listing_id: string | null;
  distributor_name: string | null;
  sku: string | null;
  packaging_type: string | null;
}

export interface PartListUsage {
  collection_id: string;
  name: string;
  archived: boolean;
  shared: boolean;
  is_owner: boolean;
  owner_name: string;
  quantity: number | null;
  checked: boolean;
  checked_at: string | null;
}

export interface PartUsage {
  summary: PartUsageSummary;
  bom_usages: PartBOMUsage[];
  orders: PartOrderUsage[];
  builds: PartBuildUsage[];
  checkouts: PartCheckoutUsage[];
  cart: PartCartUsage[];
  lists: PartListUsage[];
}

/** TanStack Query key; `['part-usage', teamId]` prefixes every part's. */
export function partUsageKey(teamId: string, partId: string) {
  return ['part-usage', teamId, partId] as const;
}

export function getPartUsage(teamId: string, partId: string) {
  return request<PartUsage>('GET', `/api/v1/teams/${teamId}/parts/${partId}/usage`);
}
