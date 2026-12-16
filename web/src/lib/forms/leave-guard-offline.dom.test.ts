import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { beforeNavigate, goto } from '$app/navigation';
import * as m from '#lib/paraglide/messages.js';
import LeaveGuard from './LeaveGuard.svelte';
import { pending } from './pending.svelte.ts';

/*
 * The window of the guard could not be fetched (the network dropped) while a
 * navigation is held back: the person is not stuck on the page. The browser's
 * own question stands in for the window, with the same title.
 */
vi.mock('./LeaveDialog.svelte', () => {
	throw new Error('Failed to fetch dynamically imported module');
});

let instance: object | null = null;
let release: (() => void) | null = null;
let go: ReturnType<typeof vi.spyOn>;
let ask: ReturnType<typeof vi.spyOn>;
const source = { count: 1, save: vi.fn(async () => {}), discard: vi.fn() };

beforeEach(() => {
	source.count = 1;
	source.save = vi.fn(async () => {
		source.count = 0;
	});
	source.discard = vi.fn(() => {
		source.count = 0;
	});
	vi.mocked(goto).mockClear();
	vi.mocked(beforeNavigate).mockClear();
	go = vi.spyOn(history, 'go').mockImplementation(() => {});
	ask = vi.spyOn(window, 'confirm');
	release = pending.register(source);
	instance = mount(LeaveGuard, { target: document.body });
	flushSync();
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	release?.();
	release = null;
	pending.settleWaiting(false);
	go.mockRestore();
	ask.mockRestore();
	document.body.innerHTML = '';
});

function hold(type: string, path: string, delta?: number) {
	const callback = vi.mocked(beforeNavigate).mock.calls.at(-1)![0];
	const cancel = vi.fn();
	callback({
		type,
		from: { url: new URL('http://localhost/a/calendar') },
		to: { url: new URL(`http://localhost${path}`) },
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

describe('a window that cannot be fetched', () => {
	it('asks with the browser own question, and OK leaves without saving, by the same step', async () => {
		ask.mockReturnValue(true);
		const cancel = hold('popstate', '/files', -1);
		await settle();
		expect(cancel).toHaveBeenCalledOnce();
		expect(ask).toHaveBeenCalledExactlyOnceWith(m.leave_title());
		expect(source.discard).toHaveBeenCalledOnce();
		expect(go).toHaveBeenCalledExactlyOnceWith(-1);
		expect(goto).not.toHaveBeenCalled();
	});

	it('stays when the question is answered Cancel: nothing is lost, nothing moves', async () => {
		ask.mockReturnValue(false);
		hold('link', '/files');
		await settle();
		expect(ask).toHaveBeenCalledOnce();
		expect(source.discard).not.toHaveBeenCalled();
		expect(go).not.toHaveBeenCalled();
		expect(goto).not.toHaveBeenCalled();
		expect(source.count).toBe(1);
	});

	it('also stands in for the window of signing out', async () => {
		ask.mockReturnValue(true);
		const signOut = vi.fn();
		pending.askBeforeLeaving(signOut);
		await settle();
		expect(ask).toHaveBeenCalledOnce();
		expect(signOut).toHaveBeenCalledOnce();
	});

	it('does not ask while nothing is held back', async () => {
		await settle();
		expect(ask).not.toHaveBeenCalled();
	});
});
