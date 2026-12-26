import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { beforeNavigate, goto } from '$app/navigation';
import type { User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import LeaveGuard from './LeaveGuard.svelte';
import { pending } from './pending.svelte.ts';

vi.mock('./LeaveDialog.svelte', () => {
	throw new Error('the chunk is gone (Orrby was upgraded)');
});

/*
 * The window of the leave guard cannot be fetched (Orrby was upgraded while
 * the tab stayed open) while a save runs (#156): the browser's own question
 * stands in for it, but it must not drop the changes nor leave before the save
 * ends, because a refusal would then come back to a page emptied of what the
 * person had typed. The save is held by a gate the test opens.
 */
let instance: object | null = null;
let release: (() => void) | null = null;
let go: ReturnType<typeof vi.spyOn>;
let open: () => void;
let source: { count: number; save: () => Promise<void>; discard: () => void };

/** What a page's save does when the gate opens: `left` is what stays pending (0 = all saved). */
function gate(left: number, effect?: () => void) {
	let resolve!: () => void;
	const opened = new Promise<void>((r) => (resolve = r));
	source.save = vi.fn(async () => {
		await opened;
		effect?.();
		source.count = left;
	});
	open = resolve;
}

function navigate(type: string, path: string | null, delta?: number) {
	const callback = vi.mocked(beforeNavigate).mock.calls.at(-1)?.[0];
	if (!callback) throw new Error('the guard did not register');
	const cancel = vi.fn();
	callback({
		type,
		from: { url: new URL('http://localhost/a/calendar') },
		to: path === null ? null : { url: new URL(`http://localhost${path}`) },
		delta,
		willUnload: false,
		cancel
	} as unknown as Parameters<typeof callback>[0]);
	return cancel;
}

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

/** A save is running, held at the gate. */
async function startSave(): Promise<{ done: Promise<boolean> }> {
	const done = pending.save();
	await settle();
	expect(pending.saving).toBe(true);
	return { done };
}

let confirm: ReturnType<typeof vi.spyOn>;

beforeAll(() => {
	confirm = vi.spyOn(window, 'confirm').mockImplementation(() => true);
});

beforeEach(() => {
	confirm.mockClear().mockImplementation(() => true);
	source = { count: 1, save: async () => {}, discard: vi.fn() };
	gate(0);
	vi.mocked(goto).mockClear();
	vi.mocked(beforeNavigate).mockClear();
	go = vi.spyOn(history, 'go').mockImplementation(() => {});
	release = pending.register(source);
	session.user = { id: 1, username: 'sam' } as unknown as User;
	instance = mount(LeaveGuard, { target: document.body });
	flushSync();
});

afterEach(() => {
	open();
	if (instance) void unmount(instance);
	instance = null;
	release?.();
	release = null;
	pending.settleWaiting(false);
	go.mockRestore();
	session.user = null;
	document.body.innerHTML = '';
});

describe('the window of the leave guard missing while a save runs', () => {
	it('never drops the changes nor leaves before the end of the save, even when the person agrees', async () => {
		gate(1);
		const { done } = await startSave();
		navigate('link', '/files');
		for (let i = 0; i < 20; i++) await settle();
		expect(confirm).toHaveBeenCalledWith(m.leave_saving_text());
		expect(source.discard).not.toHaveBeenCalled();
		expect(goto).not.toHaveBeenCalled();
		// The save is refused: the person is still on the page, with what was typed.
		open();
		await done;
		await settle();
		expect(source.discard).not.toHaveBeenCalled();
		expect(goto).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);
	});

	it('goes on by itself when the save ends and nothing is left pending', async () => {
		gate(0);
		const { done } = await startSave();
		navigate('link', '/files');
		await settle();
		expect(goto).not.toHaveBeenCalled();
		open();
		await done;
		await settle();
		expect(source.discard).not.toHaveBeenCalled();
		expect(goto).toHaveBeenCalledExactlyOnceWith(new URL('http://localhost/files'));
	});

	it('Cancel stays: the way out is forgotten and the save goes on to its end', async () => {
		confirm.mockImplementation(() => false);
		gate(0);
		const { done } = await startSave();
		navigate('link', '/files');
		await settle();
		open();
		await done;
		await settle();
		expect(source.discard).not.toHaveBeenCalled();
		expect(goto).not.toHaveBeenCalled();
	});

	it('without a save running, OK still leaves without saving (the offline case is unchanged)', async () => {
		pending.askBeforeLeaving(() => {});
		await settle();
		expect(confirm).toHaveBeenCalledWith(m.leave_title());
		expect(source.discard).toHaveBeenCalledOnce();
	});
});
