<script lang="ts">
  // Edit a part's identity and catalog fields: MPN, manufacturer, descriptions,
  // category, package, datasheet, lifecycle, and the user-added aliases.
  //
  // Only changed fields are sent, so an untouched field is never pinned against
  // enrichment or logged as an edit. Clearing an optional field sends null. A
  // rename that collides with another part shows that part with a link (409
  // PART_EXISTS); the server never merges.
  import { Dialog } from 'bits-ui';
  import { X, RefreshCw } from 'lucide-svelte';
  import { ApiError } from '$lib/api/client.js';
  import {
    updatePart,
    regeneratePartName,
    type ExistingPartRef,
    type PartEditBody,
  } from '$lib/api/parts.js';
  import type { Part, LifecycleStatus } from '$lib/types/parts.js';
  import type { Category } from '$lib/types/categories.js';
  import CategoryPicker from '$lib/components/CategoryPicker.svelte';
  import { Button } from '$lib/components/ui/button/index.js';
  import { Input } from '$lib/components/ui/input/index.js';
  import { Label } from '$lib/components/ui/label/index.js';
  import { Select } from '$lib/components/ui/select/index.js';
  import { Textarea } from '$lib/components/ui/textarea/index.js';
  import { linkAction } from '$lib/router/index.svelte.js';
  import { partLabel } from '$lib/utils/partLabel.js';

  let {
    open = $bindable(false),
    part,
    teamId,
    categories,
    onsaved,
  }: {
    open?: boolean;
    part: Part;
    teamId: string;
    categories: Category[];
    /** Called after a successful save or regenerate. */
    onsaved?: (part: Part) => void;
  } = $props();

  let mpn = $state('');
  let manufacturer = $state('');
  let shortDescription = $state('');
  let description = $state('');
  let categoryId = $state<number | null>(null);
  let pkg = $state('');
  let datasheetUrl = $state('');
  let lifecycle = $state<LifecycleStatus>('active');
  let userAliases = $state<string[]>([]);
  let newAlias = $state('');
  let keepOldMpn = $state(false);

  let saving = $state(false);
  let regenerating = $state(false);
  let error = $state('');
  let clash = $state<ExistingPartRef | null>(null);

  // Re-seed the form from the part each time the dialog opens.
  let seededFor = $state<string | null>(null);
  $effect(() => {
    if (!open) {
      seededFor = null;
      return;
    }
    if (seededFor === part.id) return;
    seededFor = part.id;
    mpn = part.mpn ?? '';
    manufacturer = part.manufacturer ?? '';
    shortDescription = part.short_description ?? '';
    description = part.description ?? '';
    categoryId = part.category_id ?? null;
    pkg = part.package ?? '';
    datasheetUrl = part.datasheet_url ?? '';
    lifecycle = part.lifecycle_status ?? 'active';
    userAliases = [...(part.user_aliases ?? [])];
    newAlias = '';
    keepOldMpn = false;
    error = '';
    clash = null;
  });

  const oldMpn = $derived(part.mpn ?? '');
  const renaming = $derived(oldMpn !== '' && mpn.trim() !== oldMpn);
  const distributorAliases = $derived(
    (part.aliases ?? []).filter((a) => !(part.user_aliases ?? []).includes(a)),
  );
  const isGeneric = $derived(!part.mpn || part.manufacturer === 'Generic');
  const nameless = $derived(!mpn.trim() && !description.trim());

  /** Normalised form value: blank → null. */
  function norm(v: string): string | null {
    const s = v.trim();
    return s === '' ? null : s;
  }

  function buildBody(): PartEditBody {
    const body: PartEditBody = {};
    const str = (key: keyof PartEditBody, value: string, original: string | null | undefined) => {
      const next = norm(value);
      if (next !== (original ?? null)) (body as Record<string, unknown>)[key] = next;
    };
    str('mpn', mpn, part.mpn);
    str('manufacturer', manufacturer, part.manufacturer);
    str('short_description', shortDescription, part.short_description);
    str('description', description, part.description);
    str('package', pkg, part.package);
    str('datasheet_url', datasheetUrl, part.datasheet_url);
    if (categoryId !== (part.category_id ?? null)) body.category_id = categoryId;
    if (lifecycle !== (part.lifecycle_status ?? 'active')) body.lifecycle_status = lifecycle;
    const before = [...(part.user_aliases ?? [])].sort();
    const after = [...userAliases].sort();
    if (before.join('\n') !== after.join('\n')) body.user_aliases = after;
    if (renaming && keepOldMpn) body.keep_old_mpn_as_alias = true;
    return body;
  }

  function addAlias() {
    const a = newAlias.trim();
    if (a && !userAliases.includes(a) && a !== mpn.trim()) userAliases = [...userAliases, a];
    newAlias = '';
  }

  function removeAlias(a: string) {
    userAliases = userAliases.filter((x) => x !== a);
  }

  function handleError(err: unknown) {
    if (err instanceof ApiError && err.code === 'PART_EXISTS') {
      clash = (err.data as { existing_part?: ExistingPartRef }).existing_part ?? null;
      error = clash ? '' : err.message;
    } else {
      error = err instanceof Error ? err.message : 'Failed to save';
    }
  }

  async function handleSave(e: Event) {
    e.preventDefault();
    if (newAlias.trim()) addAlias();
    error = '';
    clash = null;
    const body = buildBody();
    if (Object.keys(body).length === 0) {
      open = false;
      return;
    }
    saving = true;
    try {
      const updated = await updatePart(part.id, teamId, body);
      open = false;
      onsaved?.(updated);
    } catch (err) {
      handleError(err);
    } finally {
      saving = false;
    }
  }

  async function handleRegenerate() {
    error = '';
    clash = null;
    regenerating = true;
    try {
      const updated = await regeneratePartName(part.id, teamId);
      open = false;
      onsaved?.(updated);
    } catch (err) {
      handleError(err);
    } finally {
      regenerating = false;
    }
  }
</script>

<Dialog.Root bind:open>
  <Dialog.Portal>
    <Dialog.Overlay class="fixed inset-0 z-50 bg-black/80" />
    <Dialog.Content class="fixed left-1/2 top-1/2 z-50 w-full max-w-lg max-h-[90vh] overflow-y-auto -translate-x-1/2 -translate-y-1/2 rounded-lg border border-border bg-background p-6 shadow-lg">
      <Dialog.Title class="text-lg font-semibold mb-1">Edit Part</Dialog.Title>
      {#if part.scope === 'global'}
        <p class="text-xs text-muted-foreground mb-4">
          This is a shared catalog part: your edit applies for every team and is recorded in its edit history.
        </p>
      {:else}
        <div class="mb-4"></div>
      {/if}

      <form onsubmit={handleSave} class="space-y-3">
        <div class="grid grid-cols-2 gap-3">
          <div class="space-y-1">
            <Label for="ep-mpn">MPN</Label>
            <Input id="ep-mpn" class="font-mono" bind:value={mpn} placeholder="e.g. RC0402FR-0710KL" />
          </div>
          <div class="space-y-1">
            <Label for="ep-mfr">Manufacturer</Label>
            <Input id="ep-mfr" bind:value={manufacturer} placeholder="e.g. Yageo" />
          </div>
        </div>

        {#if renaming}
          <div class="rounded-md border border-border bg-muted/40 px-3 py-2 space-y-1.5">
            <label class="flex items-start gap-2 text-sm">
              <input type="checkbox" class="mt-0.5" bind:checked={keepOldMpn} />
              <span>
                Keep <span class="font-mono">{oldMpn}</span> as an alias so BOMs and scans with the old number still match
              </span>
            </label>
            <p class="text-xs text-muted-foreground">
              Leave this off when correcting a wrong MPN. Printed part QR labels encode the MPN and manufacturer — reprint them after a rename.
            </p>
          </div>
        {/if}

        <div class="space-y-1">
          <Label for="ep-short">Short description</Label>
          <Input id="ep-short" bind:value={shortDescription} placeholder="e.g. RES 10K OHM 1% 1/16W 0402" />
        </div>
        <div class="space-y-1">
          <Label for="ep-desc">Description</Label>
          <Textarea id="ep-desc" class="min-h-16" bind:value={description} placeholder="e.g. 10 kΩ ±1% 0402 thick film resistor" />
          {#if nameless}
            <p class="text-xs text-destructive">A part needs an MPN or a description.</p>
          {/if}
        </div>

        <div class="grid grid-cols-2 gap-3">
          <div class="space-y-1">
            <Label for="ep-category">Category</Label>
            <CategoryPicker value={categoryId} {categories} onSelect={(id) => { categoryId = id; }} />
          </div>
          <div class="space-y-1">
            <Label for="ep-package">Package</Label>
            <Input id="ep-package" bind:value={pkg} placeholder="e.g. 0402" />
          </div>
        </div>

        <div class="grid grid-cols-2 gap-3">
          <div class="space-y-1">
            <Label for="ep-datasheet">Datasheet URL</Label>
            <Input id="ep-datasheet" type="url" bind:value={datasheetUrl} placeholder="https://…" />
          </div>
          <div class="space-y-1">
            <Label for="ep-lifecycle">Lifecycle Status</Label>
            <Select id="ep-lifecycle" bind:value={lifecycle}>
              <option value="active">Active</option>
              <option value="nrnd">NRND</option>
              <option value="obsolete">Obsolete</option>
              <option value="deprecated">Deprecated</option>
              <option value="no_longer_available">No Longer Available</option>
            </Select>
            <p class="text-xs text-muted-foreground">May be updated by distributor data.</p>
          </div>
        </div>

        <div class="space-y-1">
          <Label for="ep-alias">Aliases</Label>
          {#if userAliases.length > 0}
            <div class="flex flex-wrap gap-1">
              {#each userAliases as a (a)}
                <span class="inline-flex items-center gap-1 rounded border border-border bg-muted px-1.5 py-0.5 font-mono text-xs">
                  {a}
                  <button type="button" class="text-muted-foreground hover:text-destructive" aria-label="Remove alias {a}" onclick={() => removeAlias(a)}>
                    <X class="h-3 w-3" />
                  </button>
                </span>
              {/each}
            </div>
          {/if}
          <div class="flex gap-2">
            <Input
              id="ep-alias"
              class="font-mono"
              bind:value={newAlias}
              placeholder="Another part number for this part"
              onkeydown={(e: KeyboardEvent) => { if (e.key === 'Enter') { e.preventDefault(); addAlias(); } }}
            />
            <Button type="button" variant="outline" size="sm" onclick={addAlias} disabled={!newAlias.trim()}>Add</Button>
          </div>
          {#if distributorAliases.length > 0}
            <p class="text-xs text-muted-foreground">
              From the distributor (refreshed on enrichment, not editable):
              <span class="font-mono">{distributorAliases.join(', ')}</span>
            </p>
          {/if}
        </div>

        {#if (part.user_edited_fields ?? []).length > 0}
          <p class="text-xs text-muted-foreground">
            Fields edited by hand (except lifecycle status) are kept when distributor data is refreshed.
          </p>
        {/if}

        {#if clash}
          <div class="rounded-md border border-destructive/50 bg-destructive/10 px-3 py-2 text-sm">
            Another part already has this MPN and manufacturer:
            <a href={`/teams/${teamId}/parts/${clash.id}`} use:linkAction class="font-mono text-primary hover:underline" onclick={() => (open = false)}>
              {clash.label || partLabel(clash)}
            </a>
          </div>
        {/if}
        {#if error}
          <p class="text-sm text-destructive">{error}</p>
        {/if}

        <div class="flex items-center justify-between gap-2 pt-2">
          <div>
            {#if isGeneric && part.category_id != null}
              <Button
                variant="ghost"
                size="sm"
                type="button"
                disabled={regenerating || saving}
                onclick={handleRegenerate}
                title="Rebuild the name and description from the category, package and parameters"
              >
                <RefreshCw class="h-4 w-4 mr-1" />
                {regenerating ? 'Regenerating…' : 'Regenerate name from parameters'}
              </Button>
            {/if}
          </div>
          <div class="flex gap-2">
            <Button variant="outline" type="button" onclick={() => (open = false)}>Cancel</Button>
            <Button type="submit" disabled={saving || nameless}>
              {saving ? 'Saving…' : 'Save Changes'}
            </Button>
          </div>
        </div>
      </form>
    </Dialog.Content>
  </Dialog.Portal>
</Dialog.Root>
