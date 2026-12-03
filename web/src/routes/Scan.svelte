<script lang="ts">
  import { onMount, onDestroy } from 'svelte';
  import Toaster from '$lib/components/common/Toaster.svelte';
  import ScanFlash from '$lib/components/mobile-scanner/ScanFlash.svelte';
  import type { NavEntry, ScanPart, PartLocation } from '$lib/components/mobile-scanner/types.js';
  import { type ScanHistoryEntry, setHistoryTeam, clearHistory } from '$lib/stores/scannerHistory.svelte.js';
  import { checkSession, listScanStorageLocations, ScanExpiredError, pairScanSession, createStreamTicket } from '$lib/api/scanner.js';
  import type { StorageLocation } from '$lib/types/inventory.js';
  import ScanMenu from '$lib/components/mobile-scanner/ScanMenu.svelte';
  import ReceiveOrder from '$lib/components/mobile-scanner/ReceiveOrder.svelte';
  import FindPart from '$lib/components/mobile-scanner/FindPart.svelte';
  import PartDetail from '$lib/components/mobile-scanner/PartDetail.svelte';
  import StockAdjustment from '$lib/components/mobile-scanner/StockAdjustment.svelte';
  import BagScan from '$lib/components/mobile-scanner/BagScan.svelte';
  import ListingPicker from '$lib/components/mobile-scanner/ListingPicker.svelte';
  import LocationInventory from '$lib/components/mobile-scanner/LocationInventory.svelte';
  import StorageAssignment from '$lib/components/mobile-scanner/StorageAssignment.svelte';
  import BuildKitting from '$lib/components/mobile-scanner/BuildKitting.svelte';
  import CollectParts from '$lib/components/mobile-scanner/CollectParts.svelte';
  import FilterParts from '$lib/components/mobile-scanner/FilterParts.svelte';
  import { noteCollectionChanged } from '$lib/components/mobile-scanner/collectionChanges.svelte.js';

  // ── Auth ──────────────────────────────────────────────────────────────────

  // The durable scan credential is the HttpOnly `partrack_scan` cookie set at pairing.
  // It is never held in JS, so it can't be read/exfiltrated by XSS and nothing lingers
  // in localStorage. The scan API calls authenticate via that cookie (no token is
  // threaded); `paired` just tracks whether we currently hold a live session.
  let paired = $state(false);

  // Older builds persisted the bearer token here; remove it so no long-lived
  // credential lingers on the device after upgrading.
  const LEGACY_TOKEN_KEY = 'scan_token';

  // ── Storage locations (fetched once, passed to all child screens) ─────────

  let locations = $state<StorageLocation[]>([]);

  async function fetchLocations() {
    try {
      const res = await listScanStorageLocations();
      locations = res.locations;
    } catch {
      // non-fatal — components degrade gracefully with empty list
    }
  }

  function handleExpired() {
    paired = false;
    clearHistory(); // drop the recent-parts view so a re-pair can't show stale entries
    stopPolling();
    sseStopped = true;
    if (reconnectTimer) { clearTimeout(reconnectTimer); reconnectTimer = null; }
    phoneES?.close();
    phoneES = null;
    topLevel = 'expired';
  }

  // ── Top-level state (outside the nav stack) ───────────────────────────────

  type TopLevel = 'loading' | 'expired';
  let topLevel = $state<TopLevel | null>('loading');

  // ── Navigation stack ──────────────────────────────────────────────────────

  let navStack = $state<NavEntry[]>([{ screen: 'menu' }]);
  let current = $derived(navStack[navStack.length - 1]);

  function goTo(entry: NavEntry) {
    navStack = [...navStack, entry];
  }

  function goReplace(entry: NavEntry) {
    navStack = [...navStack.slice(0, -1), entry];
  }

  function goBack() {
    if (navStack.length > 1) navStack = navStack.slice(0, -1);
  }

  function goBack2() {
    navStack = navStack.length > 2 ? navStack.slice(0, -2) : [{ screen: 'menu' }];
  }


  // ── Session state ─────────────────────────────────────────────────────────

  let contextOrderId = $state<string | null>(null);
  let contextOrderRef = $state<string | null>(null);

  // ── Pending context (pushed while the phone is off the menu) ───────────────
  // A desktop "Send to Scanner" push (kitting / order) that arrives while the
  // operator is mid-task must not be silently dropped. We stash it and surface a
  // tappable banner so the operator can switch when ready.
  type PendingContext =
    | { kind: 'kitting'; kittingSessionId: string; buildRef: string }
    | { kind: 'order'; orderId: string; orderRef: string }
    | { kind: 'collect'; collectionId: string; collectionName: string }
    | { kind: 'pick'; collectionId: string; collectionName: string }
    | { kind: 'filter'; collectionId: string; collectionName: string };
  let pendingContext = $state<PendingContext | null>(null);

  function applyContext(ctx: PendingContext) {
    pendingContext = null;
    navStack = [{ screen: 'menu' }];
    if (ctx.kind === 'kitting') {
      goTo({ screen: 'build_kitting', kittingSessionId: ctx.kittingSessionId, buildRef: ctx.buildRef });
    } else if (ctx.kind === 'collect' || ctx.kind === 'pick') {
      goTo({
        screen: 'collect',
        collectionId: ctx.collectionId,
        collectionName: ctx.collectionName,
        initialMode: ctx.kind,
      });
    } else if (ctx.kind === 'filter') {
      goTo({ screen: 'filter', collectionId: ctx.collectionId, collectionName: ctx.collectionName });
    } else {
      contextOrderId = ctx.orderId;
      contextOrderRef = ctx.orderRef;
      goTo({ screen: 'receive_order' });
    }
  }

  // Route an incoming context: navigate immediately when idle on the menu,
  // otherwise raise the banner so the operator isn't yanked out of a task.
  function receiveContext(ctx: PendingContext) {
    if (
      ctx.kind === 'kitting' &&
      current.screen === 'build_kitting' &&
      current.kittingSessionId === ctx.kittingSessionId
    ) {
      return; // already in this kitting session
    }
    if (
      (ctx.kind === 'collect' || ctx.kind === 'pick') &&
      current.screen === 'collect' &&
      current.collectionId === ctx.collectionId &&
      (current.initialMode ?? 'collect') === ctx.kind
    ) {
      return; // already on this list in this mode
    }
    if (
      ctx.kind === 'filter' &&
      current.screen === 'filter' &&
      current.collectionId === ctx.collectionId
    ) {
      return; // already filtering against this list
    }
    if (current.screen === 'menu') applyContext(ctx);
    else pendingContext = ctx;
  }

  // ── History part-select handler ───────────────────────────────────────────

  function handleHistoryPartSelect(entry: ScanHistoryEntry) {
    // History holds identity only; PartDetail re-fetches live stock/location on open.
    const part: ScanPart = {
      id: entry.partId,
      mpn: entry.mpn,
      description: entry.description,
      manufacturer: entry.manufacturer,
      inventory_entry_id: null,
      quantity_on_hand: null,
      storage_location: null,
    };
    goTo({ screen: 'part_detail', part });
  }

  // ── BagScan part-found handler ────────────────────────────────────────────

  function handlePartFound(part: ScanPart, bagQty: number, newEntry: boolean) {
    if (newEntry) {
      goTo({ screen: 'stock_adjustment', part, mode: 'set', initialValue: bagQty });
    } else {
      goTo({ screen: 'part_detail', part });
    }
  }

  // ── Phone SSE ─────────────────────────────────────────────────────────────

  let phoneES: EventSource | null = null;
  let sseStopped = false;
  let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  let reconnectAttempts = 0;

  // openPhoneSSE mints a fresh single-use stream ticket and opens the SSE stream
  // with it (the durable token is never placed in the URL). Because the ticket is
  // single-use, native EventSource auto-reconnect would fail with a spent ticket,
  // so on any error we close the stream and reconnect with a newly minted ticket.
  async function openPhoneSSE() {
    phoneES?.close();
    phoneES = null;
    if (!paired || sseStopped) return;

    let ticket: string;
    try {
      ticket = (await createStreamTicket()).ticket;
    } catch (e) {
      if (e instanceof ScanExpiredError) { handleExpired(); return; }
      scheduleReconnect();
      return;
    }

    const es = new EventSource(`/api/v1/scan/stream?ticket=${encodeURIComponent(ticket)}`);
    phoneES = es;
    es.onopen = () => {
      // Any list change made while the stream was down was missed — let the
      // list views refetch once.
      if (reconnectAttempts > 0) noteCollectionChanged(null);
      reconnectAttempts = 0;
    };
    es.onmessage = (e) => {
      try {
        const msg = JSON.parse(e.data) as Record<string, unknown>;
        if (msg.type === 'session_revoked') {
          // The session was ended server-side (removed from the team,
          // deactivated, or disconnected from the desktop): stop, don't reconnect.
          handleExpired();
        } else if (msg.type === 'collection_changed') {
          noteCollectionChanged((msg.collection_id as string | undefined) ?? null);
        } else if (msg.type === 'scan_context_changed') {
          if (msg.context_type === 'kitting') {
            const ksId = msg.context_kitting_session_id as string | undefined;
            const ref = (msg.context_build_ref as string) ?? '';
            if (ksId) receiveContext({ kind: 'kitting', kittingSessionId: ksId, buildRef: ref });
          } else if (
            msg.context_type === 'collect' ||
            msg.context_type === 'filter_list' ||
            msg.context_type === 'pick_list'
          ) {
            const collectionId = msg.context_collection_id as string | undefined;
            const collectionName = (msg.context_collection_name as string) ?? '';
            const kind = msg.context_type === 'filter_list'
              ? 'filter' as const
              : msg.context_type === 'pick_list'
                ? 'pick' as const
                : 'collect' as const;
            if (collectionId) receiveContext({ kind, collectionId, collectionName });
          } else {
            const orderId = (msg.context_order_id as string) ?? null;
            const orderRef = (msg.context_order_ref as string) ?? null;
            // Keep the stored order context fresh regardless of current screen.
            contextOrderId = orderId;
            contextOrderRef = orderRef;
            if (orderId) receiveContext({ kind: 'order', orderId, orderRef: orderRef ?? '' });
          }
        }
      } catch {}
    };
    es.onerror = () => {
      es.close();
      if (phoneES === es) phoneES = null;
      scheduleReconnect(); // mint a fresh ticket and reconnect
    };
  }

  // Exponential backoff with jitter, capped at 30s. Reset to 0 on a successful
  // open (es.onopen) or when the tab is brought back to the foreground.
  function scheduleReconnect() {
    if (sseStopped || reconnectTimer) return;
    const base = Math.min(30000, 1000 * 2 ** reconnectAttempts);
    const delay = base / 2 + Math.random() * (base / 2); // 0.5×–1× base
    reconnectAttempts = Math.min(reconnectAttempts + 1, 6);
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null;
      openPhoneSSE();
    }, delay);
  }

  // When the tab returns to the foreground (iOS often freezes/kills the SSE
  // socket and timers while backgrounded), recover promptly: cancel any pending
  // backoff, reset it, reconnect if the stream is gone, and poll once so context
  // pushes missed while asleep are picked up.
  function handleVisibility() {
    if (document.visibilityState !== 'visible' || sseStopped || !paired) return;
    if (reconnectTimer) { clearTimeout(reconnectTimer); reconnectTimer = null; }
    reconnectAttempts = 0;
    if (!phoneES || phoneES.readyState === EventSource.CLOSED) void openPhoneSSE();
    void pollSession();
    // Pick up storage locations created/edited on the desktop while we were away
    // (the phone fetches them once at pairing and the SSE doesn't carry them).
    void fetchLocations();
  }

  // ── Polling ───────────────────────────────────────────────────────────────

  let pollInterval: ReturnType<typeof setInterval> | null = null;

  async function pollSession() {
    if (!paired) return;
    try {
      const s = await checkSession();
      if (topLevel === 'loading') topLevel = null;
      if (s.active_kitting_session_id && current.screen === 'menu') {
        goTo({ screen: 'build_kitting', kittingSessionId: s.active_kitting_session_id, buildRef: s.active_kitting_build_ref ?? '' });
      }
    } catch (e) {
      if (e instanceof ScanExpiredError) { handleExpired(); return; }
      // network error — keep polling
    }
  }

  function startPolling() {
    pollSession();
    pollInterval = setInterval(pollSession, 10000);
  }

  function stopPolling() {
    if (pollInterval) {
      clearInterval(pollInterval);
      pollInterval = null;
    }
  }

  // ── Lifecycle ─────────────────────────────────────────────────────────────

  onMount(() => {
    // Disable pinch-to-zoom on the scanner page.
    // iOS Safari ignores user-scalable=no since iOS 10, so we also block
    // multi-touch move events which is what triggers the zoom gesture.
    const viewport = document.querySelector('meta[name="viewport"]');
    const originalContent = viewport?.getAttribute('content') ?? '';
    viewport?.setAttribute('content', 'width=device-width, initial-scale=1.0, maximum-scale=1.0, user-scalable=no');

    // Block pinch-zoom-in but allow pinch-zoom-out so the user can always
    // recover if the page somehow ends up zoomed in.
    let lastPinchDistance = 0;
    function pinchDistance(e: TouchEvent) {
      const dx = e.touches[0].clientX - e.touches[1].clientX;
      const dy = e.touches[0].clientY - e.touches[1].clientY;
      return Math.sqrt(dx * dx + dy * dy);
    }
    function onTouchStart(e: TouchEvent) {
      if (e.touches.length === 2) lastPinchDistance = pinchDistance(e);
    }
    function onTouchMove(e: TouchEvent) {
      if (e.touches.length === 2) {
        const d = pinchDistance(e);
        if (d > lastPinchDistance) e.preventDefault(); // spreading = zoom-in: block
        lastPinchDistance = d;
      }
    }
    document.addEventListener('touchstart', onTouchStart, { passive: true });
    document.addEventListener('touchmove', onTouchMove, { passive: false });
    document.addEventListener('visibilitychange', handleVisibility);

    // Pairing ticket arrives in the URL fragment (#pt=…) so it is never sent to
    // the server / proxy logs. Exchange it once for the durable token.
    let pairingTicket = '';
    if (window.location.hash.startsWith('#pt=')) {
      pairingTicket = decodeURIComponent(window.location.hash.slice(4));
      history.replaceState({}, '', window.location.pathname);
    }

    void (async () => {
      // Drop any legacy localStorage bearer token from older builds — auth is the
      // HttpOnly cookie now.
      localStorage.removeItem(LEGACY_TOKEN_KEY);

      // Redeem a pairing ticket if present; the response sets the HttpOnly scan cookie.
      if (pairingTicket) {
        try {
          await pairScanSession(pairingTicket);
        } catch {
          // ignore — a prior cookie may still be valid; the probe below decides.
        }
      }

      // Probe the session over the cookie. A confirmed expiry → expired screen; a
      // transient network error keeps us on "loading" and lets polling recover.
      let expired = false;
      try {
        const s = await checkSession();
        topLevel = null;
        setHistoryTeam(s.team_id); // load this team's recent-parts list (namespaced)
        if (s.active_kitting_session_id) {
          goTo({ screen: 'build_kitting', kittingSessionId: s.active_kitting_session_id, buildRef: s.active_kitting_build_ref ?? '' });
        }
      } catch (e) {
        if (e instanceof ScanExpiredError) expired = true;
      }
      if (expired) {
        topLevel = 'expired';
        return;
      }

      paired = true;
      sseStopped = false;
      await openPhoneSSE();
      startPolling();
      fetchLocations();
    })();

    return () => {
      viewport?.setAttribute('content', originalContent);
      document.removeEventListener('touchstart', onTouchStart);
      document.removeEventListener('touchmove', onTouchMove);
      document.removeEventListener('visibilitychange', handleVisibility);
    };
  });

  onDestroy(() => {
    stopPolling();
    sseStopped = true;
    if (reconnectTimer) { clearTimeout(reconnectTimer); reconnectTimer = null; }
    phoneES?.close();
    phoneES = null;
  });
</script>

<div class="flex h-dvh flex-col bg-black text-white overflow-hidden select-none touch-manipulation">

  <!-- ── PENDING CONTEXT BANNER (pushed while off the menu) ─────────────────── -->
  {#if pendingContext && topLevel === null && current.screen !== 'menu'}
    <div class="fixed inset-x-0 top-0 z-[60] p-2">
      <div class="flex items-center gap-3 rounded-lg border border-white/20 bg-zinc-900/95 px-3 py-2 shadow-lg backdrop-blur">
        <button
          type="button"
          class="flex min-w-0 flex-1 items-center gap-3 text-left active:opacity-70"
          onclick={() => pendingContext && applyContext(pendingContext)}
        >
          <span class="text-lg">
            {pendingContext.kind === 'kitting' ? '🧰'
              : pendingContext.kind === 'collect' ? '📋'
              : pendingContext.kind === 'pick' ? '✅'
              : pendingContext.kind === 'filter' ? '🔍'
              : '📦'}
          </span>
          <span class="min-w-0">
            <span class="block text-xs text-zinc-400">
              {pendingContext.kind === 'kitting'
                ? 'Kitting ready — tap to open'
                : pendingContext.kind === 'collect'
                  ? 'Collect ready — tap to scan'
                  : pendingContext.kind === 'pick'
                    ? 'Pick ready — tap to sort the pile'
                    : pendingContext.kind === 'filter'
                      ? 'Filter ready — tap to scan'
                      : 'Order ready — tap to receive'}
            </span>
            <span class="block truncate text-sm font-medium">
              {pendingContext.kind === 'kitting'
                ? (pendingContext.buildRef || 'Build')
                : pendingContext.kind === 'collect' || pendingContext.kind === 'pick' || pendingContext.kind === 'filter'
                  ? (pendingContext.collectionName || 'List')
                  : (pendingContext.orderRef || 'Order')}
            </span>
          </span>
        </button>
        <button
          type="button"
          aria-label="Dismiss"
          class="shrink-0 rounded p-1 text-zinc-400 active:text-white"
          onclick={() => (pendingContext = null)}
        >✕</button>
      </div>
    </div>
  {/if}

  <!-- ── LOADING ──────────────────────────────────────────────────────────── -->
  {#if topLevel === 'loading'}
    <div class="flex flex-1 flex-col items-center justify-center gap-3">
      <div class="h-8 w-8 animate-spin rounded-full border-2 border-zinc-600 border-t-white"></div>
      <p class="text-sm text-zinc-400">Connecting…</p>
    </div>

  <!-- ── EXPIRED ──────────────────────────────────────────────────────────── -->
  {:else if topLevel === 'expired'}
    <div class="flex flex-1 flex-col items-center justify-center gap-6 px-8 text-center">
      <div class="text-5xl">⏱</div>
      <div>
        <p class="text-lg font-semibold">Session expired</p>
        <p class="mt-2 text-sm text-zinc-400">
          Reconnect by scanning a new QR code on the desktop, or open the phone connection badge.
        </p>
      </div>
    </div>

  <!-- ── MENU ─────────────────────────────────────────────────────────────── -->
  {:else if current.screen === 'menu'}
    <ScanMenu
      {contextOrderRef}
      onReceiveOrder={() => goTo({ screen: 'receive_order' })}
      onBagScan={() => goTo({ screen: 'bag_scan' })}
      onFindPart={() => goTo({ screen: 'find_part', initialQuery: '' })}
      onPartSelect={handleHistoryPartSelect}
      onStorageAssignment={() => goTo({ screen: 'storage_assignment' })}
      onCollect={() => goTo({ screen: 'collect' })}
      onFilter={() => goTo({ screen: 'filter' })}
    />

  <!-- ── RECEIVE ORDER ─────────────────────────────────────────────────────── -->
  {:else if current.screen === 'receive_order'}
    <ReceiveOrder
      {locations}
      {contextOrderId}
      {contextOrderRef}
      onBack={goBack}
      onContextChange={(id, ref) => { contextOrderId = id; contextOrderRef = ref; }}
      onExpired={handleExpired}
    />

  <!-- ── BAG SCAN ──────────────────────────────────────────────────────────── -->
  {:else if current.screen === 'bag_scan'}
    <BagScan
      onBack={goBack}
      onPartFound={handlePartFound}
      onPartImported={(part, qty) => goTo({
        screen: 'part_detail', part,
        initialAdjust: { value: qty, mode: 'set', reason: 'Initial Stock' },
      })}
      onStartImport={(ctx) => goTo({ screen: 'listing_picker', context: ctx })}
      onLocationScanned={(loc: PartLocation) => goTo({ screen: 'location_inventory', locationId: loc.id, coordinate: loc.coordinate })}
      onExpired={handleExpired}
    />

  <!-- ── LISTING PICKER ────────────────────────────────────────────────────── -->
  {:else if current.screen === 'listing_picker'}
    <ListingPicker
      context={current.context}
      onBack={goBack}
      onImportDone={(part, qty) => goReplace({
        screen: 'part_detail', part,
        initialAdjust: { value: qty, mode: 'set', reason: 'Initial Stock' },
      })}
      onExpired={handleExpired}
    />

  <!-- ── FIND PART ─────────────────────────────────────────────────────────── -->
  {:else if current.screen === 'find_part'}
    <FindPart
      initialQuery={current.initialQuery}
      onBack={goBack}
      onSelectPart={(part) => goTo({ screen: 'part_detail', part })}
      onExpired={handleExpired}
    />

  <!-- ── PART DETAIL ───────────────────────────────────────────────────────── -->
  {:else if current.screen === 'part_detail'}
    <PartDetail
      {locations}
      part={current.part}
      initialAdjust={current.initialAdjust}
      onBack={goBack}
      onAdjustStock={(part, adjust) => goTo({
        screen: 'stock_adjustment', part,
        mode: adjust?.mode ?? 'adjust',
        initialValue: adjust?.value,
        initialReason: adjust?.reason,
      })}
      onExpired={handleExpired}
    />

  <!-- ── STOCK ADJUSTMENT ──────────────────────────────────────────────────── -->
  {:else if current.screen === 'stock_adjustment'}
    <StockAdjustment
      part={current.part}
      mode={current.mode}
      initialValue={current.initialValue}
      initialReason={current.initialReason}
      onBack={goBack}
      onDone={goBack2}
      onExpired={handleExpired}
    />

  <!-- ── LOCATION INVENTORY ────────────────────────────────────────────────── -->
  {:else if current.screen === 'location_inventory'}
    <LocationInventory
      {locations}
      locationId={current.locationId}
      coordinate={current.coordinate}
      onBack={goBack}
      onPartSelect={(part) => goTo({ screen: 'part_detail', part })}
      onExpired={handleExpired}
    />

  <!-- ── STORAGE ASSIGNMENT ───────────────────────────────────────────────── -->
  {:else if current.screen === 'storage_assignment'}
    <StorageAssignment
      {locations}
      refreshLocations={fetchLocations}
      onBack={goBack}
      onExpired={handleExpired}
    />

  <!-- ── BUILD KITTING ─────────────────────────────────────────────────────── -->
  {:else if current.screen === 'build_kitting'}
    <BuildKitting
      {locations}
      kittingSessionId={current.kittingSessionId}
      buildRef={current.buildRef}
      onBack={goBack}
      onExpired={handleExpired}
    />

  <!-- ── COLLECT ───────────────────────────────────────────────────────────── -->
  {:else if current.screen === 'collect'}
    <CollectParts
      {locations}
      initialCollectionId={current.collectionId ?? null}
      initialCollectionName={current.collectionName ?? null}
      initialMode={current.initialMode ?? 'collect'}
      onBack={goBack}
      onExpired={handleExpired}
    />

  <!-- ── FILTER ────────────────────────────────────────────────────────────── -->
  {:else if current.screen === 'filter'}
    <FilterParts
      initialCollectionId={current.collectionId ?? null}
      initialCollectionName={current.collectionName ?? null}
      onBack={goBack}
      onExpired={handleExpired}
    />
  {/if}

</div>

<Toaster position="top-right" />
<ScanFlash />
