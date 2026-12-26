import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { beforeNavigate, goto } from '$app/navigation';
import type { User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import LeaveGuard from './LeaveGuard.svelte';
import SaveBar from './SaveBar.svelte';
import { pending } from './pending.svelte.ts';

/*
 * Where the focus goes when a save refused while a way out waited (#156): the
 * message the page that saved marks as its refusal (`data-save-refusal`),
 * never an alert of the layout (the banner of an expired Entra ID secret
 * comes first in every Administration page); else the "Save" button of the bar.
 * The save is held by a gate the test opens: no test waits on a delay.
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

const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]');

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

describe('the focus after a refusal', () => {
	it('goes to the refusal of the page, not to a banner of the layout that comes first (Entra ID secret expired)', async () => {
		const banner = document.body.appendChild(document.createElement('div'));
		banner.setAttribute('role', 'alert');
		banner.dataset.entraBanner = 'expired';
		banner.textContent = 'The client secret of Entra ID has expired';
		const bar = document.body.appendChild(document.createElement('div'));
		bar.dataset.slot = 'save-bar';
		bar.appendChild(document.createElement('button')).textContent = m.action_save();
		let message: HTMLElement | null = null;
		gate(1, () => {
			message = document.body.appendChild(document.createElement('p'));
			message.setAttribute('role', 'alert');
			message.dataset.saveRefusal = '';
			message.textContent = 'The change was refused';
		});
		const { done } = await startSave();
		navigate('link', '/files');
		await settle();
		open();
		await done;
		await settle();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(message);
	});

	it('goes to the Save button of the bar, not to a banner of the layout, when the refusal has no message of its own', async () => {
		const banner = document.body.appendChild(document.createElement('div'));
		banner.setAttribute('role', 'alert');
		banner.textContent = 'The client secret of Entra ID has expired';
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
		expect(document.activeElement).toBe(button);
	});
});

describe('the focus falls back on the real bar', () => {
	it('goes to "Save", not to "Cancel" that comes first, when the refusal has no message of its own', async () => {
		const bar = mount(SaveBar, { target: document.body });
		try {
			flushSync();
			const names = [
				...document.querySelectorAll<HTMLElement>('[data-slot="save-bar"] button')
			].map((b) => b.textContent?.trim());
			expect(names).toEqual([m.action_cancel(), m.action_save()]);
			gate(1);
			const { done } = await startSave();
			navigate('link', '/files');
			await settle();
			open();
			await done;
			await settle();
			expect(dialog()).toBeNull();
			expect(document.activeElement?.textContent?.trim()).toBe(m.action_save());
			expect(document.activeElement?.closest('[data-slot="save-bar"]')).not.toBeNull();
		} finally {
			void unmount(bar);
		}
	});
});
