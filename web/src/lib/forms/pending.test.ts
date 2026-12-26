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

describe('a way out while a save runs (#156)', () => {
	/** A source whose save waits for the test; `left` is what stays pending when it ends. */
	function held(left: number) {
		let open!: () => void;
		const opened = new Promise<void>((resolve) => (open = resolve));
		const s = source(1);
		s.save = async () => {
			await opened;
			s.left = left;
		};
		return { s, open };
	}

	it('keeps a sign-out waiting while the save runs, even with nothing left on the list', async () => {
		const { s, open } = held(0);
		s.left = 0;
		unregister = pending.register(s);
		const action = vi.fn();
		const done = pending.save();
		pending.askBeforeLeaving(action);
		expect(action).not.toHaveBeenCalled();
		expect(pending.waiting).toBe(action);
		open();
		await done;
		pending.settleWaiting(false);
	});

	it('whenSaved tells how the running save ended, and is false when none runs', async () => {
		expect(await pending.whenSaved()).toBe(false);
		const worked = held(0);
		unregister = pending.register(worked.s);
		const done = pending.save();
		const ended = pending.whenSaved();
		worked.open();
		expect(await ended).toBe(true);
		await done;
		unregister();
		const refused = held(1);
		unregister = pending.register(refused.s);
		const second = pending.save();
		const refusedEnd = pending.whenSaved();
		refused.open();
		expect(await refusedEnd).toBe(false);
		await second;
	});

	it('whenSaved counts a save that threw as not done', async () => {
		const s = source(1);
		s.save = async () => {
			throw new Error('invalid');
		};
		unregister = pending.register(s);
		const done = pending.save().catch(() => false);
		expect(await pending.whenSaved()).toBe(false);
		await done;
		expect(pending.saving).toBe(false);
	});

	it('a source that says false has refused: save and whenSaved are false even with nothing left pending', async () => {
		const refused = source(1);
		refused.save = async () => {
			refused.left = 0;
			return false;
		};
		unregister = pending.register(refused);
		const done = pending.save();
		const ended = pending.whenSaved();
		expect(await ended).toBe(false);
		expect(await done).toBe(false);
		expect(pending.count).toBe(0);
	});

	it('a source that says true, or nothing, with nothing left is saved', async () => {
		const answered = source(1);
		answered.save = async () => {
			answered.left = 0;
			return true;
		};
		unregister = pending.register(answered);
		expect(await pending.save()).toBe(true);
		unregister();
		unregister = pending.register(source(1));
		expect(await pending.save()).toBe(true);
	});
});
