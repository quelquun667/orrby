import { flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { staleVersion } from '#lib/shell/stale.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import Deferred from './Deferred.svelte';
import StaleBanner from './StaleBanner.svelte';

/*
 * A part of the page that cannot be fetched is tried again, one attempt at a
 * time (the network coming back and the timer must not both fire), and a
 * second miss says the tab is older than the server: a banner, never a reload.
 */
type Module = { default: Component };

const Empty = (() => {}) as unknown as Component;
const miss = () => new TypeError('Failed to fetch dynamically imported module');

let mounted: object[] = [];
// Each test starts an hour later than the one before: the shared watcher remembers when it last heard a miss.
let hour = 0;

beforeEach(() => {
	vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] });
	vi.setSystemTime(new Date('2026-11-16T10:00:00Z').getTime() + ++hour * 3_600_000);
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	staleVersion.stale = false;
	staleVersion.recovered();
	vi.useRealTimers();
});

async function advance(ms: number) {
	await vi.advanceTimersByTimeAsync(ms);
	flushSync();
}

describe('Deferred retries', () => {
	it('does not fetch twice when the network is back before the timer: the timer is cancelled', async () => {
		const load = vi
			.fn<() => Promise<Module>>()
			.mockRejectedValueOnce(miss())
			.mockResolvedValue({ default: Empty });
		mounted.push(mount(Deferred, { target: document.body, props: { load } }));
		await advance(1);
		expect(load).toHaveBeenCalledTimes(1);

		// The network is back: the second attempt works.
		window.dispatchEvent(new Event('online'));
		await advance(1);
		expect(load).toHaveBeenCalledTimes(2);

		// The 10 s timer of the first failure must not fetch a third time.
		await advance(20_000);
		expect(load).toHaveBeenCalledTimes(2);
	});

	it('does not fetch twice when the timer fires first: the online listener is removed', async () => {
		const load = vi
			.fn<() => Promise<Module>>()
			.mockRejectedValueOnce(miss())
			.mockResolvedValue({ default: Empty });
		mounted.push(mount(Deferred, { target: document.body, props: { load } }));
		await advance(1);
		await advance(10_000);
		expect(load).toHaveBeenCalledTimes(2);
		window.dispatchEvent(new Event('online'));
		await advance(1);
		expect(load).toHaveBeenCalledTimes(2);
	});

	it('tells a tab that is out of date after the second miss, with a Reload button and no reload', async () => {
		const load = vi.fn<() => Promise<Module>>().mockRejectedValue(miss());
		mounted.push(mount(Deferred, { target: document.body, props: { load } }));
		mounted.push(mount(StaleBanner, { target: document.body }));
		await advance(1);
		expect(document.body.textContent).not.toContain(m.stale_text());

		await advance(10_000);
		expect(load).toHaveBeenCalledTimes(2);
		expect(document.body.textContent).toContain(m.stale_text());
		const reload = [...document.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === m.stale_reload()
		);
		expect(reload).toBeDefined();
	});

	it('a miss that is followed by a fetch that works is only the network: no banner', async () => {
		const load = vi
			.fn<() => Promise<Module>>()
			.mockRejectedValueOnce(miss())
			.mockResolvedValue({ default: Empty });
		mounted.push(mount(Deferred, { target: document.body, props: { load } }));
		await advance(1);
		await advance(10_000);
		expect(load).toHaveBeenCalledTimes(2);
		expect(staleVersion.stale).toBe(false);
	});

	it('tells its caller each time a fetch fails, and not when it works', async () => {
		const onfail = vi.fn();
		const load = vi
			.fn<() => Promise<Module>>()
			.mockRejectedValueOnce(miss())
			.mockRejectedValueOnce(miss())
			.mockResolvedValue({ default: Empty });
		mounted.push(mount(Deferred, { target: document.body, props: { load, onfail } }));
		await advance(1);
		expect(onfail).toHaveBeenCalledTimes(1);
		await advance(10_000);
		expect(onfail).toHaveBeenCalledTimes(2);
		await advance(10_000);
		expect(load).toHaveBeenCalledTimes(3);
		expect(onfail).toHaveBeenCalledTimes(2);
	});
});
