// Declarative rendering for activity-log entries. The backend emits structured,
// self-contained events; this table turns an `action` + payload into a sentence
// with clickable entity links. Adding an event type = one template line here.
//
// An action with no template falls back to the backend-provided `summary`, so a
// new backend event never breaks an older client.

import type { ActivityEntry } from '$lib/api/activityLog.js';
import { objectHref } from '$lib/objectref/registry.js';
import { OBJECT_KINDS, type ObjectKind } from '$lib/types/objectRef.js';

interface RefShape {
  type: string;
  id: string;
  label?: string;
  parent?: { type: string; id: string };
}

interface Payload {
  refs?: Record<string, RefShape>;
  values?: Record<string, unknown>;
}

interface TemplateContext {
  item: ActivityEntry;
  refs: Record<string, RefShape>;
  values: Record<string, unknown>;
}

/**
 * A sentence template, or a function choosing one from the entry — for events
 * whose wording depends on what they carry (how many orders a cart became,
 * whether a row predates a ref).
 *
 * Tokens:
 *   {subject}               the row's subject
 *   {refs.X}                payload.refs.X
 *   {values.X}              payload.values.X; {values.X|signed} prints +n / -n
 *   {list.PAGE:label}       a link to a list page (see LIST_PAGES)
 */
type Template = string | ((ctx: TemplateContext) => string);

function plural(n: unknown, word: string): string {
  return `${n} ${word}${n === 1 ? '' : 's'}`;
}

// cart.converted: name each order the cart became, up to a few; past that, the
// orders list says the rest better than a run-on sentence would.
function cartConverted({ refs, values }: TemplateContext): string {
  const keys = Object.keys(refs)
    .filter((k) => /^order_\d+$/.test(k))
    .sort((a, b) => Number(a.slice(6)) - Number(b.slice(6)));
  const n = Number(values.order_count ?? keys.length);
  if (keys.length === 0) return `Converted the cart into {list.orders:${plural(n, 'order')}}`;
  const tokens = keys.map((k) => `{refs.${k}}`);
  if (tokens.length === 1) return `Converted the cart into ${tokens[0]}`;
  if (tokens.length <= 3) {
    return `Converted the cart into ${tokens.slice(0, -1).join(', ')} and ${tokens[tokens.length - 1]}`;
  }
  return `Converted the cart into ${tokens.slice(0, 2).join(', ')} and {list.orders:${tokens.length - 2} more orders}`;
}

// action → sentence template.
export const templates: Record<string, Template> = {
  // Scanner (personal feed). scan.filter_finished and scan.part_not_found read
  // fine as their plain summary.
  'scan.bag_scanned': 'Scanned {subject}',
  'scan.part_imported': 'Imported {subject}',
  'scan.order_received': 'Received {values.qty}× {subject} on {refs.order}',
  'scan.stock_adjusted': 'Adjusted stock ({values.delta|signed}) on {subject}',
  'scan.storage_assigned': ({ refs, values }) =>
    refs.location || values.location_id
      ? 'Stored {subject} in {refs.location}'
      : 'Removed {subject} from its storage location',
  'scan.kitting_confirmed': 'Kitted {values.qty}× {subject} for {refs.build}',
  'scan.kitting_shortfall':
    'Kitting shortfall on {subject} for {refs.build}: {values.qty} of {values.quantity_needed} available',
  // Team feed
  'part.created': 'Created part {subject}',
  'part.updated': ({ values }) =>
    values.via === 'regenerate' ? 'Regenerated the name of {subject}' : 'Edited {subject} ({values.fields})',
  'part.parameter_set': 'Set {values.name} = {values.value} on {subject}',
  'part.parameter_removed': 'Removed parameter {values.name} from {subject}',
  'project.created': 'Created project {subject}',
  'bom.imported': 'Imported BOM {subject}: {values.total} lines, {values.resolved} resolved',
  'build.submitted': 'Submitted {subject} ({values.quantity}× boards)',
  'build.assembled': 'Assembled {subject} ({values.parts_deducted} part(s) deducted)',
  'build.cancelled': 'Cancelled {subject}',
  'cart.converted': cartConverted,
  'checkout.created': ({ item, values }) => {
    // Rows recorded before checkouts became the subject have nothing to link.
    const base = `Checked out ${plural(values.item_count, 'part')}`;
    if (!item.subject) return base;
    return values.reason ? `${base} in {subject}: {values.reason}` : `${base} in {subject}`;
  },
  'order.item_received': ({ refs }) =>
    refs.part ? 'Received {values.qty}× {refs.part} on {subject}' : 'Received {values.qty} unit(s) on {subject}',
  'order.received': 'Received {subject} in full ({values.lines} line(s))',
  'order.cancelled': 'Cancelled {subject}',
  'order.external_linked': 'Linked {subject} to a distributor order',
  'inventory.adjusted': 'Adjusted stock ({values.delta|signed}) on {subject}',
};

const icons: Record<string, string> = {
  'scan.order_received': '📦',
  'scan.stock_adjusted': '±',
  'scan.storage_assigned': '📍',
  'scan.part_imported': '✦',
  'scan.part_not_found': '?',
  'scan.bag_scanned': '⬡',
  'scan.kitting_confirmed': '✓',
  'scan.kitting_shortfall': '⚠',
  'part.created': '✦',
  'part.updated': '✎',
  'part.parameter_set': '✎',
  'part.parameter_removed': '✎',
  'project.created': '🗂',
  'bom.imported': '📋',
  'build.submitted': '🔧',
  'build.assembled': '🔩',
  'build.cancelled': '✕',
  'checkout.created': '➖',
  'cart.converted': '🛒',
  'order.item_received': '📦',
  'order.received': '📦',
  'order.cancelled': '✕',
  'order.external_linked': '🔗',
  'inventory.adjusted': '±',
};

// Fallback label for a ref that has no snapshot label (e.g. a build/order
// identified only by id), so the inline link still reads naturally.
const typeLabel: Record<string, string> = {
  part: 'the part',
  order: 'the order',
  build: 'the build',
  project: 'the project',
  revision: 'the revision',
  storage: 'the location',
  checkout: 'a checkout',
};

// Rows recorded before an event carried a ref kept only its id, in values.
// Recover the ref from there so old history still links.
const LEGACY_REF_IDS: Record<string, { type: string; key: string }> = {
  order: { type: 'order', key: 'order_id' },
  build: { type: 'build', key: 'build_id' },
  location: { type: 'storage', key: 'location_id' },
};

// List pages a template can link to with {list.PAGE:label}.
const LIST_PAGES: Record<string, string> = {
  orders: 'orders',
  checkouts: 'checkouts',
};

export function actionIcon(action: string): string {
  return icons[action] ?? '·';
}

function isObjectKind(t: string): t is ObjectKind {
  return (OBJECT_KINDS as string[]).includes(t);
}

// Maps an entity ref to its route, or null when it has none (e.g. a user, or a
// revision whose project isn't known) — it then renders as unlinked text.
export function routeForRef(ref: RefShape, teamId: string): string | null {
  if (isObjectKind(ref.type)) return objectHref(ref.type, teamId, ref.id, ref.parent?.id);
  // A checkout has no page of its own; its list highlights it.
  if (ref.type === 'checkout') return `/teams/${teamId}/checkouts?highlight=${encodeURIComponent(ref.id)}`;
  return null;
}

export type Segment =
  | { kind: 'text'; text: string }
  // refType/id are carried so the row can render a real ObjectRef (link + hover
  // card) rather than a bare anchor. A null label means the row has no snapshot:
  // the ObjectRef resolves the current one, showing `fallback` meanwhile.
  | {
      kind: 'ref';
      refType: string;
      id: string;
      label: string | null;
      fallback: string;
      url: string | null;
      parentId: string | null;
    }
  | { kind: 'link'; label: string; url: string };

function refSegment(ref: RefShape, teamId: string): Segment {
  return {
    kind: 'ref',
    refType: ref.type,
    id: ref.id,
    label: ref.label || null,
    fallback: typeLabel[ref.type] ?? 'item',
    url: routeForRef(ref, teamId),
    parentId: ref.parent?.id ?? null,
  };
}

// Tokenizes an entry's template and resolves each slot against its payload.
export function renderSegments(item: ActivityEntry, teamId: string): Segment[] {
  const payload = (item.payload ?? {}) as Payload;
  const ctx: TemplateContext = { item, refs: payload.refs ?? {}, values: payload.values ?? {} };
  const template = templates[item.action];
  const tmpl = typeof template === 'function' ? template(ctx) : template;
  if (!tmpl) return [{ kind: 'text', text: item.summary ?? item.action }];

  const segments: Segment[] = [];
  const re = /\{([^}]+)\}/g;
  let last = 0;
  let m: RegExpExecArray | null;
  while ((m = re.exec(tmpl)) !== null) {
    if (m.index > last) segments.push({ kind: 'text', text: tmpl.slice(last, m.index) });
    const seg = resolveSlot(m[1], ctx, teamId);
    if (seg) segments.push(seg);
    last = re.lastIndex;
  }
  if (last < tmpl.length) segments.push({ kind: 'text', text: tmpl.slice(last) });
  return segments;
}

function resolveSlot(name: string, ctx: TemplateContext, teamId: string): Segment | null {
  if (name === 'subject') {
    return ctx.item.subject ? refSegment(ctx.item.subject, teamId) : null;
  }
  if (name.startsWith('refs.')) {
    const key = name.slice(5);
    const ref = ctx.refs[key];
    if (ref) return refSegment(ref, teamId);
    const legacy = LEGACY_REF_IDS[key];
    const legacyId = legacy && ctx.values[legacy.key];
    if (legacy && typeof legacyId === 'string' && legacyId) {
      return refSegment({ type: legacy.type, id: legacyId }, teamId);
    }
    return { kind: 'text', text: typeLabel[LEGACY_REF_IDS[key]?.type ?? key] ?? key };
  }
  if (name.startsWith('values.')) {
    const [key, format] = name.slice(7).split('|');
    const v = ctx.values[key];
    if (v == null) return { kind: 'text', text: '' };
    if (format === 'signed' && typeof v === 'number') return { kind: 'text', text: v > 0 ? `+${v}` : String(v) };
    return { kind: 'text', text: String(v) };
  }
  if (name.startsWith('list.')) {
    const sep = name.indexOf(':');
    const page = LIST_PAGES[name.slice(5, sep < 0 ? undefined : sep)];
    const label = sep < 0 ? '' : name.slice(sep + 1);
    if (!page) return { kind: 'text', text: label };
    return { kind: 'link', label, url: `/teams/${teamId}/${page}` };
  }
  return null;
}
