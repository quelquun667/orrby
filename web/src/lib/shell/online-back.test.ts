import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Connection, type ConnectionSource } from './online.svelte.ts';

describe('Connection, the "back" message', () => {
	beforeEach(() => vi.useFakeTimers());
	afterEach(() => vi.useRealTimers());

	it('stays three seconds after the network returns, then goes', () => {
		const listeners = new Map<string, () => void>();
		const source: ConnectionSource = {
			navigator: { onLine: false },
			addEventListener: (type, listener) => void listeners.set(type, listener),
			removeEventListener: (type) => void listeners.delete(type)
		};
		const connection = new Connection();
		connection.start(source);
		listeners.get('online')?.();
		expect(connection.justBack).toBe(true);
		vi.advanceTimersByTime(2999);
		expect(connection.justBack).toBe(true);
		vi.advanceTimersByTime(1);
		expect(connection.justBack).toBe(false);
	});
});
