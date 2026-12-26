import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { beforeNavigate, goto } from '$app/navigation';
import type { User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import LeaveGuard from './LeaveGuard.svelte';
import { pending } from './pending.svelte.ts';

/*
 * Leaving while a save runs (#156): the way out is held back, the window says
 * "Saving" with "Stay" alone, and the way out goes on by itself when the save
 * ends with nothing left pending. A refusal keeps the person on the page. The
 * save is held by a gate the test opens: no test waits on a delay.
 */
let instance: object | null = null;
let release: (() => void) | null = null;
let go: ReturnType<typeof vi.spyOn>;
let open: () => void;
let source: { count: number; save: () => Promise<boolean | void>; discard: () => void };

/** What a page's save does when the gate opens: `left` is what stays pending (0 = all saved). */
function gate(left: number, effect?: () => void, answer?: boolean) {
	let resolve!: () => void;
	const opened = new Promise<void>((r) => (resolve = r));
	source.save = vi.fn(async () => {
		await opened;
		effect?.();
		source.count = left;
		return answer;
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

const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]');
const labels = () =>
	[...document.querySelectorAll('[role="dialog"] button')].map((b) => b.textContent?.trim());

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

function unloadBlocked(): boolean {
	const event = new Event('beforeunload', { cancelable: true });
	window.dispatchEvent(event);
	return event.defaultPrevented;
}

beforeAll(async () => {
	await import('./LeaveDialog.svelte');
});

beforeEach(() => {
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

describe('a link clicked while a save runs', () => {
	it('opens the waiting window: a title, a sentence, "Stay" alone with the focus, and no navigation yet', async () => {
		await startSave();
		const cancel = navigate('link', '/files');
		await settle();
		expect(cancel).toHaveBeenCalledOnce();
		expect(dialog()).not.toBeNull();
		expect(dialog()!.textContent).toContain(m.leave_saving_title());
		expect(dialog()!.textContent).toContain(m.leave_saving_text());
		expect(labels()).toEqual([m.leave_stay()]);
		expect(document.activeElement?.textContent?.trim()).toBe(m.leave_stay());
		// The sentence is the window's description, so that a screen reader reads it.
		const described = dialog()!.getAttribute('aria-describedby')!;
		expect(document.getElementById(described)?.textContent).toContain(m.leave_saving_text());
		expect(goto).not.toHaveBeenCalled();
	});

	it('holds the way out even when nothing is left on the list, as the save has taken it', async () => {
		source.count = 0;
		await startSave();
		expect(pending.count).toBe(0);
		const cancel = navigate('link', '/files');
		await settle();
		expect(cancel).toHaveBeenCalledOnce();
		expect(dialog()).not.toBeNull();
	});

	it('goes on once, to the target, when the save works', async () => {
		const { done } = await startSave();
		navigate('link', '/files');
		await settle();
		open();
		await done;
		await settle();
		expect(goto).toHaveBeenCalledExactlyOnceWith(new URL('http://localhost/files'));
		expect(go).not.toHaveBeenCalled();
		expect(dialog()).toBeNull();
	});

	it('stays when the save is refused: no navigation, the window closed, the focus on the message', async () => {
		const message = document.body.appendChild(document.createElement('p'));
		message.setAttribute('role', 'alert');
		message.dataset.saveRefusal = '';
		message.textContent = 'The change was refused';
		const bar = document.body.appendChild(document.createElement('div'));
		bar.dataset.slot = 'save-bar';
		bar.appendChild(document.createElement('button')).textContent = m.action_save();
		gate(1);
		const { done } = await startSave();
		navigate('link', '/files');
		await settle();
		open();
		await done;
		await settle();
		expect(goto).not.toHaveBeenCalled();
		expect(go).not.toHaveBeenCalled();
		expect(dialog()).toBeNull();
		expect(pending.count).toBe(1);
		expect(document.activeElement).toBe(message);
	});

	it('puts the focus on the Save bar when the refusal has no message of its own', async () => {
		const bar = document.body.appendChild(document.createElement('div'));
		bar.dataset.slot = 'save-bar';
		const button = bar.appendChild(document.createElement('button'));
		button.dataset.saveButton = '';
		button.textContent = m.action_save();
		gate(1);
		const { done } = await startSave();
		navigate('link', '/files');
		await settle();
		open();
		await done;
		await settle();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(button);
	});
});

describe('the browser back button while a save runs', () => {
	it('goes on by a step in the history, not by goto, when the save works', async () => {
		const { done } = await startSave();
		navigate('popstate', '/files', -1);
		await settle();
		expect(dialog()).not.toBeNull();
		expect(go).not.toHaveBeenCalled();
		open();
		await done;
		await settle();
		expect(go).toHaveBeenCalledExactlyOnceWith(-1);
		expect(goto).not.toHaveBeenCalled();
	});
});

describe('signing out while a save runs', () => {
	it('runs the action only after a save that worked', async () => {
		const out = vi.fn();
		const { done } = await startSave();
		pending.askBeforeLeaving(out);
		await settle();
		expect(out).not.toHaveBeenCalled();
		expect(dialog()).not.toBeNull();
		expect(labels()).toEqual([m.leave_stay()]);
		open();
		await done;
		await settle();
		expect(out).toHaveBeenCalledOnce();
		expect(dialog()).toBeNull();
	});

	it('never runs the action after a refusal', async () => {
		gate(1);
		const out = vi.fn();
		const { done } = await startSave();
		pending.askBeforeLeaving(out);
		await settle();
		open();
		await done;
		await settle();
		expect(out).not.toHaveBeenCalled();
		expect(pending.waiting).toBeNull();
		expect(dialog()).toBeNull();
	});
});

describe('"Stay" while the window waits', () => {
	it('forgets the way out, and the save goes on to its end with its result on the page', async () => {
		const { done } = await startSave();
		navigate('link', '/files');
		await settle();
		(document.activeElement as HTMLElement).click();
		await settle();
		expect(dialog()).toBeNull();
		expect(pending.saving).toBe(true);
		open();
		await done;
		await settle();
		expect(source.count).toBe(0);
		expect(goto).not.toHaveBeenCalled();
		expect(go).not.toHaveBeenCalled();
	});

	it('is also what Escape does', async () => {
		const { done } = await startSave();
		navigate('link', '/files');
		await settle();
		document.activeElement?.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })
		);
		await settle();
		expect(dialog()).toBeNull();
		open();
		await done;
		await settle();
		expect(goto).not.toHaveBeenCalled();
	});
});

describe('a second way out while the window waits', () => {
	it('replaces the first: one window, one navigation, to the last target', async () => {
		const { done } = await startSave();
		navigate('link', '/files');
		await settle();
		navigate('link', '/notes');
		await settle();
		expect(document.querySelectorAll('[role="dialog"]')).toHaveLength(1);
		open();
		await done;
		await settle();
		expect(goto).toHaveBeenCalledExactlyOnceWith(new URL('http://localhost/notes'));
	});

	it('replaces a waiting sign-out too: the link is the only thing done', async () => {
		const out = vi.fn();
		const { done } = await startSave();
		pending.askBeforeLeaving(out);
		await settle();
		navigate('link', '/notes');
		await settle();
		open();
		await done;
		await settle();
		expect(out).not.toHaveBeenCalled();
		expect(goto).toHaveBeenCalledExactlyOnceWith(new URL('http://localhost/notes'));
	});
});

describe('an expired session while the window waits', () => {
	it('closes the window and lets the sign-in screen be the one navigation', async () => {
		source.save = vi.fn(async () => {
			// What the page does on a 401: the session is gone, then the sign-in screen is asked for.
			await new Promise<void>((resolve) => (open = resolve));
			pending.abandon();
			session.expire();
			source.count = 0;
			navigate('goto', '/login');
		});
		const { done } = await startSave();
		navigate('link', '/files');
		await settle();
		expect(dialog()).not.toBeNull();
		open();
		await done;
		await settle();
		expect(dialog()).toBeNull();
		expect(goto).not.toHaveBeenCalled();
		expect(go).not.toHaveBeenCalled();
	});

	it('does not hold the sign-in screen the page asks for while it saves', async () => {
		const { done } = await startSave();
		session.expire();
		const cancel = navigate('goto', '/login');
		expect(cancel).not.toHaveBeenCalled();
		open();
		await done;
	});
});

describe('a save that starts behind the window of a way out already asked about', () => {
	it('turns it into the waiting window, and goes on when the save works (a link)', async () => {
		navigate('link', '/files');
		await settle();
		expect(labels()).toEqual([m.leave_stay(), m.leave_discard(), m.leave_save()]);
		const done = pending.save();
		await settle();
		expect(labels()).toEqual([m.leave_stay()]);
		expect(goto).not.toHaveBeenCalled();
		open();
		await done;
		await settle();
		expect(goto).toHaveBeenCalledExactlyOnceWith(new URL('http://localhost/files'));
		expect(dialog()).toBeNull();
	});

	it('does the same for a sign-out, which runs once after the save', async () => {
		const out = vi.fn();
		pending.askBeforeLeaving(out);
		await settle();
		const done = pending.save();
		await settle();
		expect(labels()).toEqual([m.leave_stay()]);
		open();
		await done;
		await settle();
		expect(out).toHaveBeenCalledOnce();
	});

	it('leaves the three buttons alone when the save is the one of "Save and leave"', async () => {
		navigate('link', '/files');
		await settle();
		const button = [
			...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')
		].find((b) => b.textContent?.trim() === m.leave_save())!;
		button.click();
		await settle();
		expect(pending.saving).toBe(true);
		// The button of the save in progress shows its wheel (its label then carries a "Loading" for screen readers).
		const shown = labels();
		expect(shown).toHaveLength(3);
		expect(shown[2]).toContain(m.leave_save());
		open();
		await settle();
		expect(goto).toHaveBeenCalledExactlyOnceWith(new URL('http://localhost/files'));
	});
});

describe('"Stay" while the window waits, then a refusal', () => {
	it('moves no focus later: a refusal the window no longer waits for leaves the next window alone', async () => {
		gate(1);
		const { done } = await startSave();
		navigate('link', '/files');
		await settle();
		const message = document.body.appendChild(document.createElement('p'));
		message.setAttribute('role', 'alert');
		message.textContent = 'The change was refused';
		(document.activeElement as HTMLElement).click();
		await settle();
		open();
		await done;
		await settle();
		// A later window, closed by Escape, gives the focus back to where it came from.
		const opener = document.body.appendChild(document.createElement('button'));
		opener.focus();
		pending.askBeforeLeaving(() => {});
		await settle();
		expect(dialog()).not.toBeNull();
		document.activeElement?.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })
		);
		await settle();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});
});

describe('closing the tab while a save runs', () => {
	it('warns even when nothing is left pending, and not once the save is over', async () => {
		// Nothing pending when the page is drawn: only the running save can warn.
		void unmount(instance!);
		release?.();
		source.count = 0;
		release = pending.register(source);
		instance = mount(LeaveGuard, { target: document.body });
		flushSync();
		expect(unloadBlocked()).toBe(false);
		const { done } = await startSave();
		expect(pending.count).toBe(0);
		expect(unloadBlocked()).toBe(true);
		open();
		await done;
		await settle();
		expect(unloadBlocked()).toBe(false);
	});
});

/*
 * A refusal may empty the list (the page read it again and the change is gone):
 * the source then says `false`, and the person stays, whatever the count says.
 */
describe('a refusal that leaves nothing pending (1.13.1)', () => {
	const refusalMessage = () => {
		const message = document.body.appendChild(document.createElement('p'));
		message.setAttribute('role', 'alert');
		message.dataset.saveRefusal = '';
		message.textContent = 'The change was refused';
		return message;
	};

	it('a link clicked while the save runs: the person stays, with the message under the focus', async () => {
		let message: HTMLElement | null = null;
		gate(0, () => (message = refusalMessage()), false);
		const { done } = await startSave();
		navigate('link', '/files');
		await settle();
		open();
		expect(await done).toBe(false);
		await settle();
		expect(pending.count).toBe(0);
		expect(goto).not.toHaveBeenCalled();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(message);
	});

	it('"Save and leave": the person stays, with the message under the focus', async () => {
		let message: HTMLElement | null = null;
		gate(0, () => (message = refusalMessage()), false);
		navigate('link', '/files');
		await settle();
		[...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')]
			.find((b) => b.textContent?.trim() === m.leave_save())!
			.click();
		await settle();
		open();
		await settle();
		expect(pending.count).toBe(0);
		expect(goto).not.toHaveBeenCalled();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(message);
	});

	it('signing out waits for the save and never runs after a refusal that emptied the list', async () => {
		gate(0, undefined, false);
		const { done } = await startSave();
		const action = vi.fn();
		pending.askBeforeLeaving(action);
		await settle();
		open();
		await done;
		await settle();
		expect(action).not.toHaveBeenCalled();
	});

	it('a source that says nothing (or true) with nothing left goes on, as before', async () => {
		gate(0, undefined, true);
		const { done } = await startSave();
		navigate('link', '/files');
		await settle();
		open();
		await done;
		await settle();
		expect(goto).toHaveBeenCalledExactlyOnceWith(new URL('http://localhost/files'));
	});
});

describe('"Stay" while the window waits, then a new way out before the end of the save', () => {
	it('holds the new way out again and goes on once, to the new target', async () => {
		gate(0);
		const { done } = await startSave();
		navigate('link', '/files');
		await settle();
		(document.activeElement as HTMLElement).click();
		await settle();
		expect(dialog()).toBeNull();
		// "Stay" left no wait open: the second way out is held again, not let through.
		const cancel = navigate('link', '/admin/users');
		await settle();
		expect(cancel).toHaveBeenCalledOnce();
		expect(dialog()).not.toBeNull();
		expect(dialog()!.textContent).toContain(m.leave_saving_title());
		open();
		await done;
		await settle();
		expect(goto).toHaveBeenCalledOnce();
		expect(String(vi.mocked(goto).mock.calls[0][0])).toContain('/admin/users');
		expect(dialog()).toBeNull();
	});
});
