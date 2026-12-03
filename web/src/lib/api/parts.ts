import { request, qs } from './client.js';
import type { Part, PartSummary, Parameter, Listing, CategoryParameter } from '$lib/types/parts.js';
import type { PaginatedResponse } from '$lib/types/common.js';

export interface ParamFilter {
  type: 'numeric' | 'enum';
  min?: number;
  max?: number;
  values?: string[];
}

export interface ListPartsParams {
  team_id?: string;
  q?: string;
  mpn?: string;
  category?: string;
  category_id?: number;
  package?: string;
  lifecycle_status?: string[];
  scope?: string;
  stock_status?: string[];
  param_filters?: Record<number, ParamFilter>;
  storage_location_id?: string;
  storage_cells?: string;
  limit?: number;
  offset?: number;
}

// Serializes the shared parts filter set (q, mpn, category, lifecycle, stock,
// storage, param_*) into query params. Used by both listParts and the bulk
// search-scoped listing refresh so they resolve to the same part set.
function partsQuery({ param_filters, ...rest }: ListPartsParams): URLSearchParams {
  const p = new URLSearchParams(qs(rest));
  if (param_filters) {
    for (const [id, f] of Object.entries(param_filters)) {
      if (f.type === 'numeric') {
        if (f.min !== undefined) p.set(`param_${id}_min`, String(f.min));
        if (f.max !== undefined) p.set(`param_${id}_max`, String(f.max));
      } else if (f.type === 'enum' && f.values?.length) {
        for (const v of f.values) p.append(`param_${id}_values`, v);
      }
    }
  }
  return p;
}

export function listParts(params: ListPartsParams = {}) {
  return request<PaginatedResponse<PartSummary>>('GET', `/api/v1/parts?${partsQuery(params).toString()}`);
}

// Serializes just the search/filter portion of a parts query (dropping team_id
// and pagination) into a query string. Shared by every whole-search action —
// bulk listing/parameter refresh and "add search results to list" — so they all
// resolve to the same part set the table shows.
export function partsSearchQuery(params: ListPartsParams): string {
  return partsQuery({ ...params, team_id: undefined, limit: undefined, offset: undefined }).toString();
}

// Enqueues a stock/price refresh for every refreshable listing belonging to a
// part that matches the given filters. Returns the job id + total listing count
// for progress tracking, or undefined (HTTP 204) when nothing is refreshable.
export function refreshSearchListings(teamId: string, params: ListPartsParams) {
  const q = partsSearchQuery(params);
  return request<{ job_id: string; listing_count: number } | undefined>(
    'POST', `/api/v1/teams/${teamId}/parts/refresh-listings${q ? `?${q}` : ''}`,
  );
}

export function getCategoryParameters(categoryId: number, teamId?: string) {
  const q = teamId ? `?team_id=${teamId}` : '';
  return request<CategoryParameter[]>('GET', `/api/v1/categories/${categoryId}/parameters${q}`);
}

export function getPart(partId: string, teamId?: string) {
  const q = teamId ? `?team_id=${teamId}` : '';
  return request<Part>('GET', `/api/v1/parts/${partId}${q}`);
}

export function createPart(body: Partial<Part>) {
  return request<Part>('POST', '/api/v1/parts', body);
}

export interface CreateGenericPartBody {
  team_id: string;
  category_id: number;
  package?: string;
  params: { slug: string; value: string }[];
}

/**
 * Create-or-get a generic (parametric) part. Returns the created part
 * (`existing: false`) or the matching pre-existing generic (`existing: true`).
 */
export function createGenericPart(body: CreateGenericPartBody) {
  return request<{ part_id: string; existing: boolean }>('POST', '/api/v1/parts/generic', body);
}

/** Value set for a batch generic create: an E-series across a range, or an explicit list. */
export type BatchGenericValues =
  | { mode: 'eseries'; series: string; lower: string; upper: string }
  | { mode: 'list'; list: string[] };

export interface BatchCreateGenericBody {
  team_id: string;
  category_id: number;
  package?: string;
  values: BatchGenericValues;
  /** Fixed secondary parameters applied to every created part. */
  params?: { slug: string; value: string }[];
  /** When true, plan only — synthesize identities and flag existing parts, write nothing. */
  dry_run?: boolean;
}

export interface BatchGenericItem {
  mpn: string;
  description: string;
  package: string;
  value: string;
  existing: boolean;
  part_id?: string;
}

export interface BatchGenericResult {
  dry_run: boolean;
  total: number;
  /** Present on a dry run. */
  to_create?: number;
  /** Present on a real run. */
  created?: number;
  existing: number;
  items: BatchGenericItem[];
}

/**
 * Batch create-or-get generic parts for one category + package across a value set.
 * Pass `dry_run: true` to preview the plan (counts + synthesized identities) without
 * writing.
 */
export function batchCreateGenericParts(body: BatchCreateGenericBody) {
  return request<BatchGenericResult>('POST', '/api/v1/parts/generic/batch', body);
}

export function updatePart(partId: string, body: Partial<Part>) {
  return request<Part>('PATCH', `/api/v1/parts/${partId}`, body);
}

export function enrichPart(partId: string, teamId: string, body: { sku: string; distributor_id: string }) {
  return request<{ job_id: string }>('POST', `/api/v1/teams/${teamId}/parts/${partId}/enrich`, body);
}

export function importPart(teamId: string, body: { sku: string; distributor_id: string }) {
  return request<{ part_id: string }>('POST', `/api/v1/teams/${teamId}/parts/import`, body);
}

export function addListing(partId: string, teamId: string, body: { sku: string; distributor_id: string }) {
  return request<{ job_id: string }>('POST', `/api/v1/teams/${teamId}/parts/${partId}/listings`, body);
}

export function deleteListing(partId: string, listingId: string, teamId: string) {
  return request<void>('DELETE', `/api/v1/teams/${teamId}/parts/${partId}/listings/${listingId}`);
}

export function listParameters(partId: string) {
  return request<{ user_specified: Parameter[]; distributor_sourced: Parameter[] }>(
    'GET', `/api/v1/parts/${partId}/parameters`,
  );
}

// User-parameter edits carry the acting team: required for a global part (the
// edit is authorized and attributed through that team), ignored for a team part.
export function createParameter(partId: string, teamId: string, body: { name: string; value: string; unit?: string }) {
  return request<Parameter>('POST', `/api/v1/parts/${partId}/parameters?team_id=${teamId}`, body);
}

export function deleteParameter(partId: string, teamId: string, parameterId: string) {
  return request<void>('DELETE', `/api/v1/parts/${partId}/parameters/${parameterId}?team_id=${teamId}`);
}

export function listListings(partId: string) {
  return request<{ items: Listing[] }>('GET', `/api/v1/parts/${partId}/listings`);
}

export function refreshListing(partId: string, listingId: string, teamId: string) {
  return request<{ job_id: string }>('POST', `/api/v1/teams/${teamId}/parts/${partId}/listings/${listingId}/refresh`);
}

export function refreshAllListings(partId: string, teamId: string) {
  return request<{ job_id: string; listing_count: number }>('POST', `/api/v1/teams/${teamId}/parts/${partId}/listings/refresh`);
}

// Enqueues a re-enrichment (one live distributor API call per part) for every part
// matching the given filters that has an API-integrated listing. Returns the job id
// + part count for progress tracking, or undefined (HTTP 204) when nothing is enrichable.
export function refreshSearchParameters(teamId: string, params: ListPartsParams) {
  const q = partsSearchQuery(params);
  return request<{ job_id: string; part_count: number } | undefined>(
    'POST', `/api/v1/teams/${teamId}/parts/refresh-parameters${q ? `?${q}` : ''}`,
  );
}

export interface PartAllocation {
  build_id: string;
  project_id: string;
  project_name: string;
  build_status: string;
  build_quantity: number;
  quantity_needed: number;
  quantity_reserved: number;
  quantity_received: number;
}

export function getPartAllocations(partId: string, teamId: string) {
  return request<{ items: PartAllocation[] }>('GET', `/api/v1/teams/${teamId}/parts/${partId}/allocations`);
}

export function deletePart(partId: string) {
  return request<void>("DELETE", `/api/v1/parts/${partId}`);
}
