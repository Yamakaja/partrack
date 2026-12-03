<script lang="ts" module>
  import { collectionLink } from '$lib/api/collections.js';
  import { pushToast } from '$lib/stores/toasts.svelte.js';

  /** What the copy flow needs to know about a list. */
  export interface LinkableList {
    id: string;
    name: string;
    shared: boolean;
    archived: boolean;
    is_owner: boolean;
  }

  export async function writeListLink(teamId: string, list: LinkableList, note?: string): Promise<void> {
    try {
      await navigator.clipboard.writeText(collectionLink(teamId, list.id));
      pushToast('success', 'Link copied', note);
    } catch {
      pushToast('error', 'Could not copy to the clipboard');
    }
  }

  /**
   * "Copy link" for a list. A link only opens for people who can see the list,
   * so copying a private list you own asks first (via `prompt`) whether to
   * share it; everything else copies straight away.
   */
  export function copyListLink(teamId: string, list: LinkableList, prompt: (l: LinkableList) => void): void {
    if (list.is_owner && !list.shared && !list.archived) {
      prompt(list);
      return;
    }
    void writeListLink(
      teamId, list,
      list.archived && !list.shared ? 'This list is archived, so only you can open it.' : undefined,
    );
  }
</script>

<script lang="ts">
  import { Dialog as DialogPrimitive } from 'bits-ui';
  import { Button } from '$lib/components/ui/button/index.js';
  import { updateCollection } from '$lib/api/collections.js';

  // The private-list branch of "Copy link": the link would open for nobody but
  // the owner, so offer to share the list with the team first.
  let {
    open = $bindable(false),
    teamId,
    list,
    onshared,
  }: {
    open?: boolean;
    teamId: string;
    list: LinkableList | null;
    /** The list was shared on the way (caller refetches). */
    onshared?: () => void;
  } = $props();

  let busy = $state(false);

  async function shareAndCopy() {
    if (!list || busy) return;
    busy = true;
    try {
      await updateCollection(teamId, list.id, { shared: true });
      onshared?.();
      open = false;
      await writeListLink(teamId, list, 'Shared with the team — anyone on it can open the link.');
    } catch (err) {
      pushToast('error', err instanceof Error ? err.message : 'Could not share the list');
    } finally {
      busy = false;
    }
  }

  function copyAnyway() {
    if (!list) return;
    open = false;
    void writeListLink(teamId, list, 'Only you can open this list.');
  }
</script>

<DialogPrimitive.Root bind:open>
  <DialogPrimitive.Portal>
    <DialogPrimitive.Overlay class="fixed inset-0 z-50 bg-black/80" />
    <DialogPrimitive.Content class="fixed left-1/2 top-1/2 z-50 w-full max-w-sm -translate-x-1/2 -translate-y-1/2 rounded-lg border border-border bg-background p-6 shadow-lg">
      <DialogPrimitive.Title class="text-lg font-semibold">Only you can open this list</DialogPrimitive.Title>
      <DialogPrimitive.Description class="mt-2 text-sm text-muted-foreground">
        “{list?.name ?? ''}” is private. Share it with the team so the link works for others?
      </DialogPrimitive.Description>
      <div class="mt-4 flex flex-wrap justify-end gap-2">
        <Button variant="ghost" onclick={() => (open = false)}>Cancel</Button>
        <Button variant="outline" onclick={copyAnyway}>Copy anyway</Button>
        <Button onclick={shareAndCopy} disabled={busy}>Share and copy</Button>
      </div>
    </DialogPrimitive.Content>
  </DialogPrimitive.Portal>
</DialogPrimitive.Root>
