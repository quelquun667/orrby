import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from 'vitest';
import { createHttpApi } from '#lib/api/client.ts';
import type { AddedAddon } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { addonOfPath, VISIBLE_GAP_MS, watchClosedAddons } from './gone.ts';

/*
 * A component closed to this account while its page is open (#78): a 404
 * `addon_not_found` from its routes, or the tab coming back, reads the menu
 * again once for a burst; a page of a component that left the menu is loaded
 * again, any other page is left alone.
 */
let refresh: ReturnType<typeof vi.spyOn>;
let invalidate: Mock<() => void>;
let stop: (() => void) | null = null;
let clock = Date.UTC(2026, 11, 7, 12, 0, 0);

const entry = (id: string): AddedAddon => ({ id, state: 'added', menu: [] });

function reply(status: number, code: string): typeof fetch {
	return async () =>
		new Response(JSON.stringify({ error: { code, message: 'No such component.' } }), {
			status,
			headers: { 'Content-Type': 'application/json' }
		});
}

async function flush() {
	for (let i = 0; i < 8; i++) await Promise.resolve();
}

beforeEach(() => {
	vi.useFakeTimers({ toFake: ['Date'] });
	// Every test starts long after the last read of the one before.
	clock += 10 * 60_000;
	vi.setSystemTime(clock);
	// The read the menu does: Notes is gone.
	refresh = vi.spyOn(session, 'refreshAddons').mockImplementation(async () => {
		session.addons = [entry('reminders')];
		return true;
	});
	invalidate = vi.fn<() => void>();
	session.addons = [entry('notes'), entry('reminders')];
});

afterEach(() => {
	stop?.();
	stop = null;
	session.addons = [];
	vi.useRealTimers();
	vi.restoreAllMocks();
	Object.defineProperty(document, 'hidden', { value: false, configurable: true });
});

function watch(pathname: string) {
	stop = watchClosedAddons({ pathname: () => pathname, invalidate });
}

describe('a component closed while its page is open', () => {
	it('reads the paths of the screens of a component', () => {
		expect(addonOfPath('/a/notes')).toBe('notes');
		expect(addonOfPath('/a/notes/n/12')).toBe('notes');
		expect(addonOfPath('/admin/components')).toBeNull();
		// The page of a component in the Administration (1.13.0) is not one of its screens.
		expect(addonOfPath('/admin/components/notes')).toBeNull();
		expect(addonOfPath('/a')).toBeNull();
	});

	it('ignores a badly formed address instead of throwing', () => {
		expect(addonOfPath('/a/%E0%A4%A')).toBeNull();
		expect(addonOfPath('/a/%E0%A4%A/x')).toBeNull();
	});

	it('reads the menu once for a burst of 404, and loads the page again once', async () => {
		watch('/a/notes');
		const api = createHttpApi(reply(404, 'addon_not_found'));
		const calls = Array.from({ length: 5 }, () => api.historyUsage().catch(() => undefined));
		await Promise.all(calls);
		await flush();
		expect(refresh).toHaveBeenCalledTimes(1);
		expect(invalidate).toHaveBeenCalledTimes(1);
	});

	it('reads the menu at most every 5 seconds', async () => {
		watch('/a/notes');
		const api = createHttpApi(reply(404, 'addon_not_found'));
		await api.historyUsage().catch(() => undefined);
		await flush();
		vi.setSystemTime(clock + 4_000);
		await api.historyUsage().catch(() => undefined);
		await flush();
		expect(refresh).toHaveBeenCalledTimes(1);
		vi.setSystemTime(clock + 5_100);
		await api.historyUsage().catch(() => undefined);
		await flush();
		expect(refresh).toHaveBeenCalledTimes(2);
	});

	it('does not read the menu for the 404 of an administration route, nor for another error', async () => {
		watch('/a/notes');
		await createHttpApi(reply(404, 'addon_not_found'))
			.addonImpact('nope')
			.catch(() => undefined);
		await createHttpApi(reply(404, 'not_found'))
			.historyUsage()
			.catch(() => undefined);
		await createHttpApi(reply(503, 'addon_in_error'))
			.historyUsage()
			.catch(() => undefined);
		await flush();
		expect(refresh).not.toHaveBeenCalled();
		expect(invalidate).not.toHaveBeenCalled();
	});

	it('leaves the page only when its own component left the menu', async () => {
		const api = createHttpApi(reply(404, 'addon_not_found'));
		// Another page: the menu is read, the page stays.
		watch('/files');
		await api.historyUsage().catch(() => undefined);
		await flush();
		expect(refresh).toHaveBeenCalledTimes(1);
		expect(invalidate).not.toHaveBeenCalled();
		stop?.();

		// The page of a component the account still has.
		clock += 60_000;
		vi.setSystemTime(clock);
		watch('/a/reminders');
		await api.historyUsage().catch(() => undefined);
		await flush();
		expect(refresh).toHaveBeenCalledTimes(2);
		expect(invalidate).not.toHaveBeenCalled();
	});

	it('reads the menu when the tab comes back, once for a burst and at most once a minute', async () => {
		watch('/a/notes');
		for (let i = 0; i < 3; i++) document.dispatchEvent(new Event('visibilitychange'));
		await flush();
		expect(refresh).toHaveBeenCalledTimes(1);
		expect(invalidate).toHaveBeenCalledTimes(1);

		vi.setSystemTime(clock + VISIBLE_GAP_MS - 1_000);
		document.dispatchEvent(new Event('visibilitychange'));
		await flush();
		expect(refresh).toHaveBeenCalledTimes(1);

		vi.setSystemTime(clock + VISIBLE_GAP_MS + 1_000);
		document.dispatchEvent(new Event('visibilitychange'));
		await flush();
		expect(refresh).toHaveBeenCalledTimes(2);
	});

	it('does nothing when the tab goes to the background', async () => {
		watch('/a/notes');
		Object.defineProperty(document, 'hidden', { value: true, configurable: true });
		document.dispatchEvent(new Event('visibilitychange'));
		await flush();
		expect(refresh).not.toHaveBeenCalled();
	});

	it('does not load the page again when the session is gone (401)', async () => {
		refresh.mockResolvedValue(false);
		watch('/a/notes');
		document.dispatchEvent(new Event('visibilitychange'));
		await flush();
		expect(invalidate).not.toHaveBeenCalled();
	});
});

describe('a signal inside the window of the last read is not lost', () => {
	/** The timers too: the read at the end of the window is a timeout. */
	function useClock() {
		vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] });
		vi.setSystemTime(clock);
	}

	it('a 404 two seconds after the tab came back reads the menu when the 5 s window ends', async () => {
		useClock();
		watch('/a/notes');
		// The tab comes back: the menu is read (nothing changed yet for the page).
		refresh.mockImplementationOnce(async () => true);
		document.dispatchEvent(new Event('visibilitychange'));
		await flush();
		expect(refresh).toHaveBeenCalledTimes(1);
		expect(invalidate).not.toHaveBeenCalled();

		// The administrator closes the component; a click gets the 404 inside the window.
		await vi.advanceTimersByTimeAsync(2_000);
		const api = createHttpApi(reply(404, 'addon_not_found'));
		await api.historyUsage().catch(() => undefined);
		await flush();
		expect(refresh).toHaveBeenCalledTimes(1);

		// The window ends: one read, and the page is left.
		await vi.advanceTimersByTimeAsync(3_200);
		await flush();
		expect(refresh).toHaveBeenCalledTimes(2);
		expect(invalidate).toHaveBeenCalledTimes(1);
	});

	it('a burst inside the window waits for one read only', async () => {
		useClock();
		watch('/a/notes');
		refresh.mockImplementationOnce(async () => true);
		document.dispatchEvent(new Event('visibilitychange'));
		await flush();
		await vi.advanceTimersByTimeAsync(1_000);
		const api = createHttpApi(reply(404, 'addon_not_found'));
		for (let i = 0; i < 4; i++) {
			await api.historyUsage().catch(() => undefined);
			await flush();
		}
		await vi.advanceTimersByTimeAsync(10_000);
		await flush();
		expect(refresh).toHaveBeenCalledTimes(2);
		expect(invalidate).toHaveBeenCalledTimes(1);
	});

	it('stopping the watch cancels the read that waits', async () => {
		useClock();
		watch('/a/notes');
		refresh.mockImplementationOnce(async () => true);
		document.dispatchEvent(new Event('visibilitychange'));
		await flush();
		await vi.advanceTimersByTimeAsync(1_000);
		await createHttpApi(reply(404, 'addon_not_found'))
			.historyUsage()
			.catch(() => undefined);
		await flush();
		stop?.();
		stop = null;
		await vi.advanceTimersByTimeAsync(70_000);
		await flush();
		expect(refresh).toHaveBeenCalledTimes(1);
		expect(invalidate).not.toHaveBeenCalled();
	});
});
