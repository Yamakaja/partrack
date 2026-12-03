<script lang="ts">
  import { type Snippet, tick } from 'svelte';
  import { DropdownMenu as DropdownMenuPrimitive, Tooltip as TooltipPrimitive } from 'bits-ui';
  import { linkAction } from '$lib/router/index.svelte';
  import { Ellipsis, Search } from 'lucide-svelte';
  import { paletteStore } from '$lib/stores/palette.svelte.js';
  import { activeTeamStore } from '$lib/stores/activeTeam.svelte.js';
  import HelpButton from '$lib/components/help/HelpButton.svelte';
  import { Button } from '$lib/components/ui/button/index.js';
  import TopbarMenuScope from './TopbarMenuScope.svelte';

  let {
    title,
    breadcrumbs = [],
    badges,
    actions,
    menuActions,
  }: {
    title: string;
    breadcrumbs?: { label: string; href?: string }[];
    badges?: Snippet;
    /** Primary actions — always rendered inline. */
    actions?: Snippet;
    /**
     * Secondary actions, written as <TopbarAction> elements. Inline when the
     * topbar has room for them, folded into a "…" menu when it doesn't.
     */
    menuActions?: Snippet;
  } = $props();

  let showSearch = $derived(!!activeTeamStore.current);

  // ── Fit ──────────────────────────────────────────────────────────────────
  //
  // Pure width thresholds are container queries on the root (`@container`),
  // so they follow the space the activity panel leaves rather than the
  // viewport: below 42rem the breadcrumbs hide and the search is icon-only.
  //
  // Everything else depends on what the page put in the topbar, so it is
  // measured (ResizeObserver on the cells). When the row is crowded, space is
  // given up in this order:
  //   1. the search box shrinks (32rem → 14rem) — it only ever grows into
  //      space the title, badges and actions don't need — and stops being
  //      centred once centring would squeeze either side;
  //   2. breadcrumbs (root first), then badges (last first), are dropped
  //      until the left cell is down to LEFT_RESERVE;
  //   3. the secondary actions (`menuActions`) fold into a "…" menu;
  //   4. the search collapses to its icon;
  //   5. the actions move to a row of their own.
  // The title truncates only once the rest is gone. Every input is a natural
  // width that doesn't depend on the outcome, so the layout can't flip-flop.

  const GAP = 8; // gap-2 inside the left and right cells
  const COL_GAP = 16; // gap-x-4 between the cells
  const ICON_W = 32; // the "…" trigger and the icon-only search
  const TITLE_MIN = 128; // the title keeps at least this much (or its own width)
  const LEFT_RESERVE = 320; // room kept for title + badges before actions fold

  let gridEl = $state<HTMLElement>();
  let navEl = $state<HTMLElement>();
  let titleEl = $state<HTMLElement>();
  let badgesEl = $state<HTMLElement>();
  let primaryEl = $state<HTMLElement>();
  let inlineEl = $state<HTMLElement>();
  let helpEl = $state<HTMLElement>();

  let folded = $state(false);
  let stacked = $state(false);
  let compactSearch = $state(false);
  let centred = $state(false);
  let searchWidth = $state<number | null>(null);
  let hiddenCrumbs = $state(0); // leading breadcrumbs dropped for space
  let badgesBox = $state<{ width: number; margin: number } | null>(null);

  const clamp = (v: number, lo: number, hi: number) => Math.max(lo, Math.min(v, hi));
  const widthOf = (el: Element) => el.getBoundingClientRect().width;

  function measure() {
    if (!gridEl) return;
    const width = gridEl.clientWidth;
    if (width === 0) return;
    const rem = parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;

    // Natural widths (+1px against sub-pixel rounding). Hidden crumbs and the
    // folded actions stay rendered out of flow, so they still measure.
    const crumbWs = navEl && getComputedStyle(navEl).display !== 'none' ? [...navEl.children].map(widthOf) : [];
    const titleW = (titleEl?.scrollWidth ?? 0) + 1;
    const badgeWs = badgesEl ? [...badgesEl.children].map(widthOf) : [];
    const badgeMargin = width >= 48 * rem ? 20 : 4; // space between title and badges
    const badgesW = (count: number) =>
      count ? GAP + badgeMargin + badgeWs.slice(0, count).reduce((s, w) => s + w + GAP, -GAP) : 0;
    const restW = titleW + badgesW(badgeWs.length); // left cell minus breadcrumbs
    const crumbsW = (count: number) => {
      const shown = crumbWs.slice(crumbWs.length - count);
      return shown.length ? shown.reduce((s, w) => s + w + GAP, 0) : 0; // incl. gap to the title
    };
    const leftW = restW + crumbsW(crumbWs.length);
    const minLeft = Math.min(titleW, TITLE_MIN);
    const wantLeft = Math.min(leftW, LEFT_RESERVE);

    // Same threshold as the `@2xl:` classes below.
    const narrow = width < 42 * rem;
    const searchMin = !showSearch ? 0 : narrow ? ICON_W : 14 * rem;
    const searchMax = clamp(0.35 * width, 14 * rem, 32 * rem);

    const primaryW = primaryEl ? widthOf(primaryEl) : 0;
    const fixedRight = (primaryW ? primaryW + GAP : 0) + (helpEl ? widthOf(helpEl) : 0) + 1;
    const inlineRaw = menuActions && inlineEl ? widthOf(inlineEl) : 0;
    const hasMenu = inlineRaw > 0;
    const inlineW = hasMenu ? inlineRaw + GAP : 0;
    const moreW = hasMenu ? ICON_W + GAP : 0;
    // Room for the right-hand cell on the title row, given a search width.
    const forRight = (search: number) => width - 2 * COL_GAP - search;

    let nextFolded = false;
    let nextCompact = narrow;
    let nextStacked = false;
    if (fixedRight + inlineW > forRight(searchMin) - wantLeft) {
      nextFolded = hasMenu;
      const rightW = fixedRight + moreW;
      if (rightW > forRight(searchMin) - minLeft) {
        if (showSearch && rightW <= forRight(ICON_W) - minLeft) {
          nextCompact = true;
        } else {
          nextStacked = true;
          // A row of their own may fit them all after all.
          nextFolded = hasMenu && fixedRight + inlineW > width;
        }
      }
    }
    const rightW = fixedRight + (nextFolded ? moreW : inlineW);

    // Centring the search needs both side columns as wide as the wider side;
    // when that leaves the search under 20rem, drop it and let the title use
    // what the actions don't.
    const centredSpare = width - 2 * COL_GAP - 2 * Math.max(leftW, rightW);
    const nextCentred = showSearch && !nextStacked && !nextCompact && width >= 72 * rem && centredSpare >= 20 * rem;
    const spare = nextStacked
      ? width - COL_GAP - leftW
      : nextCentred
        ? centredSpare
        : width - 2 * COL_GAP - rightW - leftW;
    const nextSearch = !showSearch ? 0 : nextCompact ? ICON_W : clamp(spare, 14 * rem, searchMax);

    // Whatever the left cell ends up with: drop breadcrumbs from the root end
    // until the rest fits, then badges from the far end; the title truncates.
    const leftAvail = nextStacked
      ? width - COL_GAP - nextSearch
      : nextCentred
        ? (width - 2 * COL_GAP - nextSearch) / 2
        : width - 2 * COL_GAP - nextSearch - rightW;
    let shown = crumbWs.length;
    while (shown > 0 && restW + crumbsW(shown) > leftAvail) shown--;
    let shownBadges = badgeWs.length;
    while (shownBadges > 0 && titleW + badgesW(shownBadges) > leftAvail) shownBadges--;

    folded = nextFolded;
    compactSearch = nextCompact;
    stacked = nextStacked;
    centred = nextCentred;
    searchWidth = nextCompact ? null : nextSearch;
    hiddenCrumbs = crumbWs.length - shown;
    // Badges come from the page's snippet, so instead of hiding them one by
    // one the box is sized to the ones that fit; the rest wrap onto a second,
    // clipped line.
    badgesBox = shownBadges
      ? { width: Math.ceil(badgesW(shownBadges) - GAP - badgeMargin), margin: badgeMargin }
      : { width: 0, margin: -GAP };
  }

  $effect(() => {
    const els = [gridEl, primaryEl, inlineEl, helpEl].filter((e): e is HTMLElement => !!e);
    const ro = new ResizeObserver(() => measure());
    for (const e of els) ro.observe(e);
    // Title and badge text change without the cells changing size.
    const mo = new MutationObserver(() => measure());
    if (titleEl) mo.observe(titleEl, { childList: true, characterData: true, subtree: true });
    if (badgesEl) mo.observe(badgesEl, { childList: true, characterData: true, subtree: true });
    return () => {
      ro.disconnect();
      mo.disconnect();
    };
  });

  $effect(() => {
    void title;
    void breadcrumbs;
    void showSearch;
    tick().then(measure);
  });

  let menuOpen = $state(false);
</script>

<div class="@container sticky top-0 z-10 border-b border-border bg-background/95 backdrop-blur px-6 py-3">
  <div
    bind:this={gridEl}
    class="grid items-center gap-x-4 gap-y-2 {stacked
      ? 'grid-cols-[minmax(0,1fr)_auto]'
      : centred
        ? 'grid-cols-[minmax(0,1fr)_auto_minmax(max-content,1fr)]'
        : 'grid-cols-[minmax(0,1fr)_auto_auto]'}"
  >
    <!-- Left: breadcrumbs + title + badges. Under pressure the breadcrumbs
         give way first, then whole badges, and the title truncates last. -->
    <div class="flex items-center gap-2 text-lg leading-none min-w-0 overflow-hidden">
      {#if breadcrumbs.length > 0}
        <nav
          bind:this={navEl}
          class="relative hidden @2xl:flex items-center gap-2 min-w-0 overflow-hidden shrink-[1000] text-muted-foreground {hiddenCrumbs === breadcrumbs.length ? '-mr-2' : ''}"
        >
          {#each breadcrumbs as crumb, i}
            <!-- Dropped crumbs stay rendered (out of flow) so they still measure. -->
            <span
              class="flex w-max shrink-0 items-center gap-2 {i < hiddenCrumbs ? 'invisible absolute left-0 top-0' : ''}"
              aria-hidden={i < hiddenCrumbs ? 'true' : undefined}
              inert={i < hiddenCrumbs}
            >
              {#if crumb.href}
                <a href={crumb.href} use:linkAction title={crumb.label} class="max-w-48 truncate hover:text-foreground transition-colors">{crumb.label}</a>
              {:else}
                <span class="max-w-48 truncate" title={crumb.label}>{crumb.label}</span>
              {/if}
              <span class="select-none">/</span>
            </span>
          {/each}
        </nav>
      {/if}
      <h1
        bind:this={titleEl}
        class="font-semibold truncate min-w-0 py-0.5"
        {title}
      >{title}</h1>
      {#if badges}
        <div
          bind:this={badgesEl}
          class="flex flex-wrap content-start items-center gap-2 h-6 shrink-0 overflow-hidden ml-1 @3xl:ml-5"
          style:width={badgesBox ? `${badgesBox.width}px` : undefined}
          style:margin-left={badgesBox ? `${badgesBox.margin}px` : undefined}
        >
          {@render badges()}
        </div>
      {/if}
    </div>

    <!-- Center: search (only when inside a team). Opens the command palette. -->
    {#if showSearch}
      <div data-tour="search" class="flex justify-center">
        <button
          onclick={() => { paletteStore.open = true; }}
          style:width={searchWidth ? `${searchWidth}px` : undefined}
          class="{compactSearch ? 'hidden' : 'hidden @2xl:flex'} items-center gap-2 w-[clamp(14rem,35cqw,32rem)] rounded-lg border border-border bg-muted/40 px-3 py-1.5 text-sm text-muted-foreground hover:bg-muted/70 hover:border-border/80 transition-colors"
        >
          <Search class="size-3.5 shrink-0" />
          <span class="flex-1 truncate text-left">Search parts, projects...</span>
          <kbd class="inline-flex items-center rounded border border-border bg-background px-1.5 py-0.5 text-xs font-mono">⌘K</kbd>
        </button>
        <TooltipPrimitive.Provider>
          <TooltipPrimitive.Root>
            <TooltipPrimitive.Trigger
              onclick={() => { paletteStore.open = true; }}
              aria-label="Search parts, projects (⌘K)"
              aria-keyshortcuts="Meta+K"
              class="{compactSearch ? 'inline-flex' : 'inline-flex @2xl:hidden'} size-8 items-center justify-center rounded-lg border border-border bg-muted/40 text-muted-foreground hover:bg-muted/70 hover:text-foreground transition-colors"
            >
              <Search class="size-4" />
            </TooltipPrimitive.Trigger>
            <TooltipPrimitive.Content
              sideOffset={6}
              class="z-50 flex items-center gap-2 rounded-md bg-primary px-3 py-1.5 text-xs text-primary-foreground animate-in fade-in-0 zoom-in-95"
            >
              Search parts, projects
              <kbd class="rounded border border-primary-foreground/30 px-1 font-mono">⌘K</kbd>
            </TooltipPrimitive.Content>
          </TooltipPrimitive.Root>
        </TooltipPrimitive.Provider>
      </div>
    {:else}
      <div></div>
    {/if}

    <!-- Right: secondary actions (inline or folded), primary actions, help -->
    <div class="relative flex items-center justify-end gap-2" class:col-span-2={stacked} class:flex-wrap={stacked}>
      {#if menuActions}
        <!-- Always rendered so its natural width can be measured; when folded
             it is taken out of flow, hidden and inert. -->
        <div
          bind:this={inlineEl}
          class="flex w-max items-center gap-2 {folded ? 'invisible absolute right-0 top-0 h-0 overflow-hidden pointer-events-none' : ''}"
          inert={folded}
          aria-hidden={folded ? 'true' : undefined}
        >
          {@render menuActions()}
        </div>
      {/if}
      {#if actions}
        <div bind:this={primaryEl} class="flex shrink-0 items-center gap-2 empty:hidden">
          {@render actions()}
        </div>
      {/if}
      {#if menuActions && folded}
        <DropdownMenuPrimitive.Root bind:open={menuOpen}>
          <DropdownMenuPrimitive.Trigger>
            {#snippet child({ props })}
              <Button {...props} variant="outline" size="sm" class="w-8 px-0" aria-label="More actions" title="More actions">
                <Ellipsis class="h-4 w-4" />
              </Button>
            {/snippet}
          </DropdownMenuPrimitive.Trigger>
          <DropdownMenuPrimitive.Portal>
            <DropdownMenuPrimitive.Content
              align="end"
              sideOffset={4}
              class="z-50 min-w-44 overflow-hidden rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-md data-[state=open]:animate-in data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=open]:fade-in-0 data-[state=closed]:zoom-out-95 data-[state=open]:zoom-in-95"
            >
              <TopbarMenuScope>
                {@render menuActions()}
              </TopbarMenuScope>
            </DropdownMenuPrimitive.Content>
          </DropdownMenuPrimitive.Portal>
        </DropdownMenuPrimitive.Root>
      {/if}
      <div bind:this={helpEl} class="flex shrink-0">
        <HelpButton />
      </div>
    </div>
  </div>
</div>
