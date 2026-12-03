<script lang="ts">
  import type { Snippet } from 'svelte';
  import type { Ban } from 'lucide-svelte';
  import { DropdownMenu } from 'bits-ui';
  import { Button } from '$lib/components/ui/button/index.js';
  import { DropdownMenuSeparator } from '$lib/components/ui/dropdown-menu/index.js';
  import { cn } from '$lib/utils/cn.js';
  import { inTopbarMenu } from './topbarActions.js';

  // One secondary page action for the Topbar's `menuActions` snippet. Renders
  // as an outline button when the topbar has room, and as a menu item inside
  // the "…" overflow menu when it doesn't.
  let {
    icon: Icon,
    onclick,
    disabled = false,
    destructive = false,
    separated = false,
    title,
    children,
  }: {
    icon?: typeof Ban;
    onclick: () => void;
    disabled?: boolean;
    /** Red text (and border, inline) — delete / cancel actions. */
    destructive?: boolean;
    /** In the overflow menu, draw a separator above this item. */
    separated?: boolean;
    /** Tooltip (inline) — e.g. why the action is disabled. */
    title?: string;
    children: Snippet;
  } = $props();

  const inMenu = inTopbarMenu();
</script>

{#if inMenu}
  {#if separated}<DropdownMenuSeparator />{/if}
  <DropdownMenu.Item
    {disabled}
    {title}
    onSelect={onclick}
    class={cn(
      'relative flex cursor-default select-none items-center gap-2 rounded-sm px-2 py-1.5 text-sm outline-none transition-colors data-highlighted:bg-accent data-highlighted:text-accent-foreground data-disabled:pointer-events-none data-disabled:opacity-50',
      destructive && 'text-destructive data-highlighted:text-destructive',
    )}
  >
    {#if Icon}<Icon class="h-4 w-4 shrink-0" />{/if}
    {@render children()}
  </DropdownMenu.Item>
{:else}
  <Button
    variant="outline"
    size="sm"
    {disabled}
    {title}
    {onclick}
    class={destructive ? 'text-destructive border-destructive hover:bg-destructive/10 hover:text-destructive' : ''}
  >
    {#if Icon}<Icon class="h-4 w-4 mr-1" />{/if}
    {@render children()}
  </Button>
{/if}
