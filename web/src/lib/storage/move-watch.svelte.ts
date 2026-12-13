import type { OldStorage, StorageMove } from '#lib/api/types.ts';
import { isOpen } from '#lib/storage/move.ts';

/*
 * What the band of the pages (MoveBanner) knows about the storage move, and
 * who tells it. The band reads the server once when an administrator opens
 * the app; the Administration > Storage page reports every answer it gets.
 * The band asks again every minute only while it has a reason to: a move is
 * open, or the reminder of the old storage is due. A server that never moved
 * its storage is therefore asked once, not once a minute for every
 * administrator on every page. A move started from another browser shows at
 * the next load of the page.
 */
export const moveSeen = $state<{ move: StorageMove | null; old: OldStorage | null }>({
	move: null,
	old: null
});

/** Records the last answer (the band's own, or the page's). */
export function reportMove(move: StorageMove | null, old: OldStorage | null): void {
	moveSeen.move = move;
	moveSeen.old = old;
}

/** True when the last answer gives a reason to ask again: an open move, or a reminder due. */
export function needsWatching(move: StorageMove | null, old: OldStorage | null): boolean {
	return isOpen(move) || old?.remind === true;
}
