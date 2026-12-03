<script lang="ts">
  import { X, StickyNote } from 'lucide-svelte';
  import PartCell from '$lib/components/parts/PartCell.svelte';
  import UserRef from '$lib/components/objectref/UserRef.svelte';
  import { Checkbox } from '$lib/components/ui/checkbox/index.js';
  import type { CollectionItem } from '$lib/api/collections.js';
  import { formatAbsolute, formatRelative } from '$lib/utils/date.js';

  // One list row: selection checkbox, two-line part cell, inline-editable
  // quantity and note, delete. Quantity NULL renders as a warning "—" —
  // quantitative verbs skip those rows, so the row is where the user fixes them.
  let {
    teamId,
    item,
    onupdate,
    ondelete,
    oncheck,
    showChecker = false,
  }: {
    teamId: string;
    item: CollectionItem;
    /**
     * Say who ticked the row. Off on a private list where every tick is the
     * owner's own — there it would only be noise.
     */
    showChecker?: boolean;
    onupdate: (itemId: string, body: { quantity?: number | null; note?: string | null }) => Promise<void>;
    ondelete: (itemId: string) => Promise<void>;
    /** `range` is set when the user shift-clicked (select through from the last click). */
    oncheck: (itemId: string, checked: boolean, range: boolean) => void;
  } = $props();

  const checked = $derived(item.checked_at !== null);

  let editingQty = $state(false);
  let qtyValue = $state('');
  let editingNote = $state(false);
  let noteValue = $state('');

  function startQtyEdit() {
    qtyValue = item.quantity != null ? String(item.quantity) : '';
    editingQty = true;
  }

  async function saveQty() {
    if (!editingQty) return;
    editingQty = false;
    const trimmed = qtyValue.trim();
    const next = trimmed === '' ? null : Number.parseInt(trimmed, 10);
    if (next !== null && (!Number.isFinite(next) || next <= 0)) return;
    if (next === item.quantity) return;
    await onupdate(item.id, { quantity: next });
  }

  function startNoteEdit() {
    noteValue = item.note ?? '';
    editingNote = true;
  }

  async function saveNote() {
    if (!editingNote) return;
    editingNote = false;
    const next = noteValue.trim() === '' ? null : noteValue.trim();
    if (next === item.note) return;
    await onupdate(item.id, { note: next });
  }

  function qtyKey(e: KeyboardEvent) {
    if (e.key === 'Enter') { e.preventDefault(); saveQty(); }
    else if (e.key === 'Escape') editingQty = false;
  }

  function noteKey(e: KeyboardEvent) {
    if (e.key === 'Enter') { e.preventDefault(); saveNote(); }
    else if (e.key === 'Escape') editingNote = false;
  }

  function focusOnMount(el: HTMLInputElement) {
    el.focus();
    el.select();
  }
</script>

<div class="group border-b border-border px-3 py-2 {checked ? 'bg-accent/40' : ''}">
  <div class="grid grid-cols-[auto_minmax(0,1fr)_64px_auto] items-center gap-2">
    <Checkbox
      {checked}
      label={checked ? 'Deselect row' : 'Select row'}
      onchange={(next, e) => oncheck(item.id, next, e.shiftKey)}
    />
    <PartCell
      partId={item.part_id}
      mpn={item.mpn}
      {teamId}
      manufacturer={item.manufacturer}
      description={item.description}
      lifecycle={item.lifecycle_status}
      imageUrl={item.image_url}
      availableQty={item.available_qty}
      neededQty={item.quantity}
      stockRingClass="ring-card"
    />
    <div class="text-right">
      {#if editingQty}
        <input
          use:focusOnMount
          bind:value={qtyValue}
          onkeydown={qtyKey}
          onblur={() => (editingQty = false)}
          inputmode="numeric"
          class="w-full rounded border border-input bg-background px-1.5 py-0.5 text-right text-xs tabular-nums focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        />
      {:else}
        <button
          onclick={startQtyEdit}
          title={item.quantity == null ? 'No quantity — click to set' : 'Edit quantity'}
          class="w-full rounded px-1.5 py-0.5 text-right text-xs tabular-nums hover:bg-accent/60
            {item.quantity == null ? 'text-warning font-medium' : ''}"
        >
          {item.quantity != null ? item.quantity.toLocaleString() : '—'}
        </button>
      {/if}
    </div>
    <!-- Both icons always occupy space; the note toggle reveals via opacity so
         rows never change size on hover (hover cards need a stable cursor target). -->
    <div class="flex items-center gap-1">
      <button
        onclick={startNoteEdit}
        title={item.note ? 'Edit note' : 'Add note'}
        class="text-muted-foreground/60 opacity-0 transition-opacity hover:text-foreground focus-visible:opacity-100 group-hover:opacity-100 {editingNote ? 'opacity-100' : ''}"
      >
        <StickyNote class="h-3.5 w-3.5" />
      </button>
      <button
        onclick={() => ondelete(item.id)}
        title="Remove from list"
        class="text-muted-foreground/50 hover:text-destructive"
      >
        <X class="h-3.5 w-3.5" />
      </button>
    </div>
  </div>

  {#if editingNote}
    <input
      use:focusOnMount
      bind:value={noteValue}
      onkeydown={noteKey}
      onblur={saveNote}
      placeholder="Note…"
      class="mt-1 ml-6 w-[calc(100%-1.5rem)] rounded border border-input bg-background px-1.5 py-0.5 text-xs italic focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
    />
  {:else if item.note}
    <button
      onclick={startNoteEdit}
      class="mt-0.5 ml-6 block w-[calc(100%-1.5rem)] truncate rounded px-1.5 text-left text-[11px] italic text-muted-foreground hover:bg-accent/60"
      title="Edit note"
    >
      {item.note}
    </button>
  {/if}

  {#if showChecker && checked && item.checked_by_name}
    <div
      class="mt-0.5 ml-6 px-1.5 text-[10.5px] text-muted-foreground"
      title="Checked by {item.checked_by_name} · {formatAbsolute(item.checked_at)}"
    >
      <UserRef name={item.checked_by_name} seed={item.checked_by} />
      · {formatRelative(item.checked_at)}
    </div>
  {/if}
</div>
