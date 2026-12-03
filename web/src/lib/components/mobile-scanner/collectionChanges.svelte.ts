// Live list changes on the phone.
//
// The phone's /scan/stream forwards the team hub's `collection_changed` (a
// private list reaches only its owner; a shared one the whole team), and
// Scan.svelte bumps this signal for each. Views that show a list's rows watch
// `seq` and refetch, so a tick made at the desktop — or by a teammate on a
// shared list — appears without leaving the screen.
//
// `collectionId` null means "anything may have changed" (the stream just
// (re)connected and events may have been missed while it was down).
export const collectionChanges = $state<{ seq: number; collectionId: string | null }>({
  seq: 0,
  collectionId: null,
});

export function noteCollectionChanged(collectionId: string | null) {
  collectionChanges.collectionId = collectionId;
  collectionChanges.seq += 1;
}
