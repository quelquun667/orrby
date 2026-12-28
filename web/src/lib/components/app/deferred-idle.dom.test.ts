import { flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import Deferred from './Deferred.svelte';

/*
 * A deferred part is fetched when the browser is idle after the first render:
 * not while the page is being drawn, and not later than a short timeout, so a
 * dialog asked for just after the list shows has its code already.
 */
const Empty = (() => {}) as unknown as Component;
let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	delete (window as { requestIdleCallback?: unknown }).requestIdleCallback;
	delete (window as { cancelIdleCallback?: unknown }).cancelIdleCallback;
	document.body.innerHTML = '';
});

describe('Deferred preloading', () => {
	it('asks for the code at idle, with a short timeout, and not at the first render', () => {
		let idle: () => void = () => {};
		const request = vi.fn((cb: () => void) => {
			idle = cb;
			return 1;
		});
		window.requestIdleCallback = request as never;
		window.cancelIdleCallback = vi.fn();
		const load = vi.fn(async () => ({ default: Empty }));
		mounted.push(mount(Deferred, { target: document.body, props: { load } }));
		flushSync();
		expect(load).not.toHaveBeenCalled();
		const [, options] = request.mock.calls[0] as unknown as [unknown, { timeout: number }];
		expect(options.timeout).toBeLessThanOrEqual(500);

		idle();
		expect(load).toHaveBeenCalledTimes(1);
	});

	it('asks for the code at once when it is needed already, without waiting for the idle callback', () => {
		const request = vi.fn(() => 1);
		window.requestIdleCallback = request as never;
		window.cancelIdleCallback = vi.fn();
		const load = vi.fn(async () => ({ default: Empty }));
		mounted.push(mount(Deferred, { target: document.body, props: { load, now: true } }));
		flushSync();
		expect(load).toHaveBeenCalledTimes(1);

		const idleLoad = vi.fn(async () => ({ default: Empty }));
		mounted.push(
			mount(Deferred, { target: document.body, props: { load: idleLoad, now: false } })
		);
		flushSync();
		expect(idleLoad).not.toHaveBeenCalled();
	});
	it('fetches an on-demand part only when it is needed, never when the browser is idle', () => {
		let idle: () => void = () => {};
		const request = vi.fn((cb: () => void) => {
			idle = cb;
			return 1;
		});
		window.requestIdleCallback = request as never;
		window.cancelIdleCallback = vi.fn();
		const load = vi.fn(async () => ({ default: Empty }));
		mounted.push(
			mount(Deferred, { target: document.body, props: { load, onDemand: true, now: false } })
		);
		flushSync();
		// Nothing is scheduled for the idle time, and a stray callback fetches nothing.
		expect(request).not.toHaveBeenCalled();
		idle();
		expect(load).not.toHaveBeenCalled();

		// Needed now: fetched at once, still without an idle callback.
		const needed = vi.fn(async () => ({ default: Empty }));
		mounted.push(
			mount(Deferred, {
				target: document.body,
				props: { load: needed, onDemand: true, now: true }
			})
		);
		flushSync();
		expect(needed).toHaveBeenCalledTimes(1);
		expect(request).not.toHaveBeenCalled();
	});
});
