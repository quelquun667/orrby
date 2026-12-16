import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { beforeNavigate, goto } from '$app/navigation';
import type { User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import LeaveGuard from './LeaveGuard.svelte';
import { pending } from './pending.svelte.ts';

/*
 * The leave guard: with changes pending, leaving asks with three buttons and
 * the focus on "Stay"; Escape stays; closing the tab is warned about only
 * while something is pending. A back or forward button goes on by the same
 * step in the history (#122), and the window is there as soon as it is needed.
 */
let instance: object | null = null;
let release: (() => void) | null = null;

function withPending(count: number) {
	release = pending.register({ count, save: async () => {}, discard: () => {} });
}

function unloadBlocked(): boolean {
	const event = new Event('beforeunload', { cancelable: true });
	window.dispatchEvent(event);
	return event.defaultPrevented;
}

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	release?.();
	release = null;
	pending.settleWaiting(false);
	document.body.innerHTML = '';
});

describe('the leave guard', () => {
	// The window is fetched by the guard once the page is drawn (see Deferred); a cold
	// import in the test runner can take longer than a wait, so it is loaded first.
	beforeAll(async () => {
		await import('./LeaveDialog.svelte');
	});

	it('asks with the focus on Stay, and Escape stays', async () => {
		withPending(1);
		instance = mount(LeaveGuard, { target: document.body });
		flushSync();
		const leave = vi.fn();
		pending.askBeforeLeaving(leave);
		flushSync();
		await vi.waitFor(() =>
			expect(document.activeElement?.textContent?.trim()).toBe(m.leave_stay())
		);
		const labels = [...document.querySelectorAll('[role="dialog"] button')].map((b) =>
			b.textContent?.trim()
		);
		expect(labels).toEqual([m.leave_stay(), m.leave_discard(), m.leave_save()]);

		document.activeElement?.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })
		);
		flushSync();
		await vi.waitFor(() => expect(document.querySelector('[role="dialog"]')).toBeNull());
		expect(leave).not.toHaveBeenCalled();
		expect(pending.waiting).toBeNull();
	});

	it('warns before the tab closes only while something is pending', () => {
		withPending(0);
		instance = mount(LeaveGuard, { target: document.body });
		flushSync();
		expect(unloadBlocked()).toBe(false);
		release?.();
		withPending(1);
		flushSync();
		expect(unloadBlocked()).toBe(true);
	});
});

/** A navigation, as SvelteKit's router reports it to beforeNavigate. */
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

const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]');
const press = (label: string) =>
	[...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')]
		.find((b) => b.textContent?.trim() === label)!
		.click();

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

describe('a navigation held back by the guard', () => {
	let go: ReturnType<typeof vi.spyOn>;
	// What a page's pending list does: a save that worked empties it, a refused one leaves it.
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
		release = pending.register(source);
		session.user = { id: 1, username: 'sam' } as unknown as User;
		instance = mount(LeaveGuard, { target: document.body });
		flushSync();
	});
	afterEach(() => {
		go.mockRestore();
		session.user = null;
	});

	it('goes on by the same step in the history after "Leave without saving" (#122)', async () => {
		const cancel = navigate('popstate', '/files', -1);
		await settle();
		expect(cancel).toHaveBeenCalledOnce();
		expect(dialog()).not.toBeNull();
		press(m.leave_discard());
		await settle();
		expect(go).toHaveBeenCalledExactlyOnceWith(-1);
		expect(goto).not.toHaveBeenCalled();
		expect(dialog()).toBeNull();
	});

	it('goes forward by the same step after "Save and leave"', async () => {
		navigate('popstate', '/files', 2);
		await settle();
		press(m.leave_save());
		await settle();
		expect(source.save).toHaveBeenCalledTimes(1);
		expect(go).toHaveBeenCalledExactlyOnceWith(2);
		expect(goto).not.toHaveBeenCalled();
	});

	it('asks, then goes on, when the page it was going to has no URL to give (outside Orrby)', async () => {
		const cancel = navigate('popstate', null, -1);
		await settle();
		expect(cancel).toHaveBeenCalledOnce();
		expect(dialog()).not.toBeNull();
		press(m.leave_discard());
		await settle();
		expect(go).toHaveBeenCalledExactlyOnceWith(-1);
		expect(goto).not.toHaveBeenCalled();
	});

	it('goes by goto for a link, a page added to the history as the person asked', async () => {
		navigate('link', '/files');
		await settle();
		press(m.leave_discard());
		await settle();
		expect(goto).toHaveBeenCalledExactlyOnceWith(new URL('http://localhost/files'));
		expect(go).not.toHaveBeenCalled();
	});

	it('stays when the save is refused: no step, no navigation, the changes still pending', async () => {
		source.save.mockImplementationOnce(async () => {});
		navigate('popstate', '/files', -1);
		await settle();
		press(m.leave_save());
		await settle();
		expect(go).not.toHaveBeenCalled();
		expect(goto).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);
		expect(dialog()).toBeNull();
	});

	it('stays when the save met an expired session: the sign-in screen is already coming', async () => {
		source.save.mockImplementationOnce(async () => {
			source.count = 0;
			session.user = null;
		});
		navigate('popstate', '/files', -1);
		await settle();
		press(m.leave_save());
		await settle();
		expect(go).not.toHaveBeenCalled();
		expect(goto).not.toHaveBeenCalled();
	});

	it('stays on "Stay", with nothing to go on to afterwards', async () => {
		navigate('popstate', '/files', -1);
		await settle();
		press(m.leave_stay());
		await settle();
		expect(go).not.toHaveBeenCalled();
		expect(goto).not.toHaveBeenCalled();
		expect(dialog()).toBeNull();
	});
});

describe('the window when a navigation is held back at once', () => {
	let idle: ReturnType<typeof vi.fn>;
	beforeEach(() => {
		vi.mocked(beforeNavigate).mockClear();
		// A browser that never gets idle: only a need for the window can fetch it.
		idle = vi.fn(() => 1);
		Object.assign(window, { requestIdleCallback: idle, cancelIdleCallback: vi.fn() });
	});
	afterEach(() => {
		if (instance) void unmount(instance);
		instance = null;
		Reflect.deleteProperty(window, 'requestIdleCallback');
		Reflect.deleteProperty(window, 'cancelIdleCallback');
	});

	it('opens as soon as the guard holds a link back, without waiting for the idle fetch', async () => {
		instance = mount(LeaveGuard, { target: document.body });
		flushSync();
		// Changes become pending, and the person clicks a link right away.
		release = pending.register({ count: 1, save: async () => {}, discard: () => {} });
		navigate('link', '/files');
		await vi.waitFor(() => expect(dialog()).not.toBeNull(), { timeout: 2000 });
		expect(idle).toHaveBeenCalled();
	});
});

describe('the keyboard in the window', () => {
	async function openFrom(opener: HTMLElement) {
		opener.focus();
		withPending(1);
		instance = mount(LeaveGuard, { target: document.body });
		flushSync();
		vi.mocked(beforeNavigate).mockClear();
		pending.askBeforeLeaving(() => {});
		flushSync();
		await vi.waitFor(() => expect(dialog()).not.toBeNull());
		await settle();
	}
	const key = (target: Element, name: string, shiftKey = false) =>
		target.dispatchEvent(new KeyboardEvent('keydown', { key: name, shiftKey, bubbles: true }));

	it('keeps Tab inside the window: from the last button it wraps, and the focus cannot leave', async () => {
		const opener = document.body.appendChild(document.createElement('button'));
		await openFrom(opener);
		const buttons = [...document.querySelectorAll<HTMLElement>('[role="dialog"] button')];
		buttons.at(-1)!.focus();
		key(buttons.at(-1)!, 'Tab');
		await settle();
		expect(dialog()!.contains(document.activeElement)).toBe(true);
		opener.focus();
		await settle();
		expect(dialog()!.contains(document.activeElement)).toBe(true);
	});

	it('gives the focus back to the button that opened it when Escape closes it', async () => {
		const opener = document.body.appendChild(document.createElement('button'));
		await openFrom(opener);
		key(document.activeElement ?? document.body, 'Escape');
		await settle();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});
});
