import { onAddonNotFound } from '#lib/api/index.ts';
import { ADDON_GONE_GAP_MS, session } from '#lib/auth/session.svelte.ts';

/*
 * A component an administrator closed to this account (or removed) while a
 * page of it is open (#78). Two things tell the page:
 *  - a 404 `addon_not_found` from the component's routes (api/client.ts calls
 *    `onAddonNotFound`; session.svelte.ts reads the menu again, once for a
 *    burst, at most every 5 s);
 *  - the tab coming back to the front: the menu is read again, at most once a
 *    minute.
 * Once the menu is read, a page `/a/<id>` whose component left it is loaded
 * again: its `load` shows the "not found" page of a component never added.
 * A signal that falls inside the window of the last read is not lost: one read
 * is made when the window ends.
 */

/** The tab coming back reads the menu at most once in this time. */
export const VISIBLE_GAP_MS = 60_000;

/** The id of the component whose page the path is (`/a/notes`, `/a/notes/x`), or null. */
export function addonOfPath(pathname: string): string | null {
	const match = /^\/a\/([^/]+)(?:\/|$)/.exec(pathname);
	if (!match) return null;
	try {
		return decodeURIComponent(match[1]);
	} catch {
		// A badly formed address (`/a/%E0%A4%A`) is no component's page.
		return null;
	}
}

/**
 * Whether a page of a component is open for one the account no longer has.
 * `invalidate` loads it again (SvelteKit's `invalidateAll`).
 */
export async function leaveClosedAddon(
	pathname: string,
	invalidate: () => Promise<void> | void
): Promise<void> {
	const id = addonOfPath(pathname);
	if (id === null || session.addons.some((addon) => addon.id === id)) return;
	await invalidate();
}

/**
 * Starts watching. `pathname` tells the page that is open; returns how to
 * stop. Both signals end the same way: the menu is read (shared with the
 * other reads in flight), then the page is left if its component is gone.
 */
export function watchClosedAddons(options: {
	pathname: () => string;
	invalidate: () => Promise<void> | void;
}): () => void {
	/** The reads and the page change in flight: a burst of signals leaves the page once. */
	let running: Promise<void> | null = null;
	/** The one read waiting for the end of a window (a signal came inside it). */
	let waiting: { timer: ReturnType<typeof setTimeout>; at: number } | null = null;
	function after(minGapMs: number): Promise<void> {
		running ??= (async () => {
			// Null: the last read is recent enough, nothing was read and nothing changed.
			const read = await session.refreshAddonsShared(minGapMs);
			if (read === null) waitForWindow(minGapMs);
			// Not true: nothing was read, or the session is gone (false).
			if (read !== true) return;
			await leaveClosedAddon(options.pathname(), options.invalidate);
		})().finally(() => {
			running = null;
		});
		return running;
	}
	function waitForWindow(minGapMs: number) {
		const wait = session.addonsReadWaitMs(minGapMs);
		// Read right now (a read was in flight when the signal came, and it ended).
		if (wait <= 0) return;
		const at = Date.now() + wait;
		// One read is waiting: keep the earlier one.
		if (waiting && waiting.at <= at) return;
		if (waiting) clearTimeout(waiting.timer);
		const timer = setTimeout(() => {
			waiting = null;
			void after(minGapMs);
		}, wait + 50);
		waiting = { timer, at };
	}
	// The 404 hook of the client: the session already reads the menu; this leaves the page after it.
	onAddonNotFound(() => void after(ADDON_GONE_GAP_MS));
	const onVisible = () => {
		if (!document.hidden) void after(VISIBLE_GAP_MS);
	};
	document.addEventListener('visibilitychange', onVisible);
	return () => {
		if (waiting) clearTimeout(waiting.timer);
		waiting = null;
		document.removeEventListener('visibilitychange', onVisible);
		// Back to the session's own handler: the menu is read again, no page to leave.
		onAddonNotFound(() => void session.refreshAddonsShared(ADDON_GONE_GAP_MS));
	};
}
