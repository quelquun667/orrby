import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Connection, type ConnectionSource } from './online.svelte.ts';

function fakeWindow(onLine: boolean) {
	const listeners = new Map<string, Set<() => void>>();
	const source: ConnectionSource = {
		navigator: { onLine },
		addEventListener: (type, listener) => {
			if (!listeners.has(type)) listeners.set(type, new Set());
			listeners.get(type)!.add(listener);
		},
		removeEventListener: (type, listener) => void listeners.get(type)?.delete(listener)
	};
	return {
		source,
		fire: (type: 'online' | 'offline') =>
			listeners.get(type)?.forEach((listener) => listener()),
		count: () => [...listeners.values()].reduce((sum, set) => sum + set.size, 0)
	};
}

describe('Connection', () => {
	beforeEach(() => vi.useFakeTimers());
	afterEach(() => vi.useRealTimers());

	it('starts from what the browser says', () => {
		expect(
			(() => {
				const connection = new Connection();
				connection.start(fakeWindow(false).source);
				return connection.online;
			})()
		).toBe(false);
	});

	it('goes offline, then says "back" for a few seconds', () => {
		const win = fakeWindow(true);
		const connection = new Connection();
		connection.start(win.source);
		expect(connection.online).toBe(true);
		expect(connection.justBack).toBe(false);

		win.fire('offline');
		expect(connection.online).toBe(false);

		win.fire('online');
		expect(connection.online).toBe(true);
		expect(connection.justBack).toBe(true);
		vi.advanceTimersByTime(Connection.BACK_MS);
		expect(connection.justBack).toBe(false);
	});

	it('does not say "back" when it never left', () => {
		const win = fakeWindow(true);
		const connection = new Connection();
		connection.start(win.source);
		win.fire('online');
		expect(connection.justBack).toBe(false);
	});

	it('going offline again cancels the "back" message', () => {
		const win = fakeWindow(false);
		const connection = new Connection();
		connection.start(win.source);
		win.fire('online');
		win.fire('offline');
		expect(connection.justBack).toBe(false);
		expect(connection.online).toBe(false);
	});

	it('stops listening when stopped', () => {
		const win = fakeWindow(true);
		const connection = new Connection();
		const stop = connection.start(win.source);
		expect(win.count()).toBe(2);
		stop();
		expect(win.count()).toBe(0);
	});
});
