import { afterEach, describe, expect, it, vi } from 'vitest';
import { pending, type PendingSource } from './pending.svelte.ts';

function source(initial: number): PendingSource & { left: number; discarded: number } {
	return {
		left: initial,
		discarded: 0,
		get count() {
			return this.left;
		},
		async save() {
			this.left = 0;
		},
		discard() {
			this.left = 0;
			this.discarded++;
		}
	};
}

let unregister: (() => void) | null = null;
afterEach(() => {
	unregister?.();
	unregister = null;
	pending.settleWaiting(false);
});

describe('askBeforeLeaving', () => {
	it('runs the action at once when nothing is pending', () => {
		const action = vi.fn();
		pending.askBeforeLeaving(action);
		expect(action).toHaveBeenCalledOnce();
		expect(pending.waiting).toBeNull();
	});

	it('holds the action back while changes are pending', () => {
		unregister = pending.register(source(2));
		const action = vi.fn();
		pending.askBeforeLeaving(action);
		expect(action).not.toHaveBeenCalled();
		expect(pending.waiting).toBe(action);
	});

	it('drops the action on "Stay": nothing is signed out', () => {
		unregister = pending.register(source(2));
		const action = vi.fn();
		pending.askBeforeLeaving(action);
		expect(pending.settleWaiting(false)).toBeNull();
		expect(pending.waiting).toBeNull();
		expect(action).not.toHaveBeenCalled();
	});

	it('hands the action over on "go on", once', () => {
		unregister = pending.register(source(2));
		const action = vi.fn();
		pending.askBeforeLeaving(action);
		expect(pending.settleWaiting(true)).toBe(action);
		expect(pending.settleWaiting(true)).toBeNull();
	});
});

describe('abandon', () => {
	it('drops the changes and any waiting action', () => {
		const changes = source(3);
		unregister = pending.register(changes);
		pending.askBeforeLeaving(vi.fn());
		pending.abandon();
		expect(changes.discarded).toBe(1);
		expect(pending.count).toBe(0);
		expect(pending.waiting).toBeNull();
	});
});
