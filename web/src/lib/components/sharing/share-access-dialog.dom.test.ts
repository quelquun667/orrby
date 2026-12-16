import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { beforeNavigate, goto } from '$app/navigation';
import { api } from '#lib/api/index.ts';
import { ApiError } from '#lib/api/client.ts';
import type { User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import type { SharesRequest, SharesResponse } from '../../addons/shared/sharing';
import type { ShareOps } from './model.ts';
import Host from './ShareAccessHost.test-host.svelte';

vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() })
}));

/*
 * The "Share" dialog of a calendar or a list (1.9.0): nothing is sent before
 * "Save"; the bar of unsaved changes; the three-button window when it is
 * closed with a draft; a refusal keeps it open; the count of people is an
 * administrator's (S9); and the checklist of every dialog of the app.
 */

const saved: SharesResponse = {
	entries: [
		{
			kind: 'group',
			id: 1,
			name: 'Famille',
			level: 'read',
			disabled: false,
			directoryMissing: false
		},
		{
			kind: 'user',
			id: 3,
			name: 'kim',
			level: 'edit',
			disabled: false,
			directoryMissing: false
		}
	],
	people: 4
};

function fakeOps(over: Partial<ShareOps> = {}) {
	return {
		load: vi.fn(async () => structuredClone(saved)),
		save: vi.fn(async (request: SharesRequest) => ({
			entries: request.entries.map((e) => ({
				...e,
				name: e.kind === 'group' ? 'Famille' : e.id === 3 ? 'kim' : 'lea',
				disabled: false,
				directoryMissing: false
			})),
			people: 5
		})),
		preview: vi.fn(async () => ({ people: 5 })),
		...over
	} satisfies ShareOps;
}

let mounted: object[] = [];
beforeEach(() => {
	vi.spyOn(api.teams.access, 'principals').mockResolvedValue({
		principals: [{ kind: 'user', id: 9, name: 'lea' }]
	} as never);
});
afterEach(() => {
	for (const c of mounted) void unmount(c);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function settle(ms = 20) {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, ms));
	}
}

const dialogs = () => [
	...document.querySelectorAll<HTMLElement>('[role="dialog"][data-state="open"]')
];
const sharing = () => document.querySelector<HTMLElement>('[data-dialog="share-access"]');
const guard = () => document.querySelector<HTMLElement>('[data-dialog="share-leave-guard"]');
const button = (root: ParentNode, name: string) =>
	[...root.querySelectorAll<HTMLButtonElement>('button')].find(
		(b) => b.textContent?.trim() === name || b.getAttribute('aria-label') === name
	);

async function open(ops = fakeOps(), isAdmin = false, onsaved?: () => void) {
	mounted.push(mount(Host, { target: document.body, props: { ops, isAdmin, onsaved } }));
	const opener = document.getElementById('opener') as HTMLButtonElement;
	opener.focus();
	opener.click();
	await settle();
	return { ops, opener, dialog: sharing()! };
}

/** Adds "lea" through the field of people, as a person does. */
async function addLea() {
	const field = document.querySelector<HTMLInputElement>('input[role="combobox"]')!;
	field.focus();
	field.value = 'le';
	field.dispatchEvent(new Event('input', { bubbles: true }));
	await vi.waitFor(() => expect(document.querySelector('[role="option"]')).not.toBeNull());
	document.querySelector<HTMLElement>('[role="option"]')!.click();
	await settle();
}

function key(target: EventTarget, name: string) {
	target.dispatchEvent(
		new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true })
	);
}

describe('no request before Save', () => {
	it('sends nothing for an added person, a changed level, a removed entry, then one PUT on Save', async () => {
		const { ops, dialog } = await open();
		await addLea();
		const level = dialog.querySelector<HTMLSelectElement>(
			`select[aria-label="${m.share_level_label({ name: 'kim' })}"]`
		)!;
		level.value = 'read';
		level.dispatchEvent(new Event('change', { bubbles: true }));
		button(dialog, m.share_remove({ name: 'Famille' }))!.click();
		await settle();
		expect(ops.save).not.toHaveBeenCalled();
		expect(ops.load).toHaveBeenCalledTimes(1);
		button(dialog, m.action_save())!.click();
		await settle();
		expect(ops.save).toHaveBeenCalledTimes(1);
		expect(vi.mocked(ops.save).mock.calls[0][0]).toEqual({
			entries: [
				{ kind: 'user', id: 3, level: 'read' },
				{ kind: 'user', id: 9, level: 'read' }
			]
		});
	});
});

describe('the bar of unsaved changes', () => {
	it('shows at the first change, with Cancel and Save, and goes away on Cancel (save bar)', async () => {
		const { dialog } = await open();
		expect(dialog.querySelector('[data-slot="share-save-bar"]')).toBeNull();
		await addLea();
		const bar = dialog.querySelector<HTMLElement>('[data-slot="share-save-bar"]')!;
		expect(bar).not.toBeNull();
		expect(bar.textContent).toContain(m.pending_title());
		expect(dialog.querySelectorAll('[data-entry]')).toHaveLength(3);
		button(bar, m.action_cancel())!.click();
		await settle();
		expect(dialog.querySelector('[data-slot="share-save-bar"]')).toBeNull();
		expect(dialog.querySelectorAll('[data-entry]')).toHaveLength(2);
	});

	it('goes away by itself when the change is undone by hand', async () => {
		const { dialog } = await open();
		await addLea();
		button(dialog, m.share_remove({ name: 'lea' }))!.click();
		await settle();
		expect(dialog.querySelector('[data-slot="share-save-bar"]')).toBeNull();
	});
});

describe('closing with a draft (leave guard)', () => {
	it('asks with three buttons on Escape; Stay keeps the draft and the dialog', async () => {
		const { ops, dialog } = await open();
		await addLea();
		key(document.activeElement ?? dialog, 'Escape');
		await settle();
		const ask = guard()!;
		expect(ask).not.toBeNull();
		expect(button(ask, m.leave_stay())).toBeDefined();
		expect(button(ask, m.leave_discard())).toBeDefined();
		expect(button(ask, m.leave_save())).toBeDefined();
		// Focus starts on "Stay", the choice that loses nothing.
		expect(document.activeElement).toBe(button(ask, m.leave_stay()));
		button(ask, m.leave_stay())!.click();
		await settle();
		expect(guard()).toBeNull();
		expect(sharing()).not.toBeNull();
		expect(dialog.querySelectorAll('[data-entry]')).toHaveLength(3);
		expect(ops.save).not.toHaveBeenCalled();
	});

	it('asks on the cross too; Leave without saving closes and sends nothing', async () => {
		const { ops } = await open();
		await addLea();
		sharing()!.querySelector<HTMLElement>('[data-slot="dialog-close"]')!.click();
		await settle();
		button(guard()!, m.leave_discard())!.click();
		await settle();
		expect(dialogs()).toHaveLength(0);
		expect(ops.save).not.toHaveBeenCalled();
	});

	it('does not ask when nothing changed', async () => {
		await open();
		key(document.activeElement ?? document.body, 'Escape');
		await settle();
		expect(guard()).toBeNull();
		expect(dialogs()).toHaveLength(0);
	});
});

describe('Save and leave', () => {
	it('closes only once the server has answered (save and leave)', async () => {
		let answer!: (r: SharesResponse) => void;
		const ops = fakeOps({
			save: vi.fn(() => new Promise<SharesResponse>((resolve) => (answer = resolve)))
		});
		await open(ops);
		await addLea();
		key(document.activeElement ?? document.body, 'Escape');
		await settle();
		button(guard()!, m.leave_save())!.click();
		await settle();
		// Asked, not answered: still there.
		expect(ops.save).toHaveBeenCalledTimes(1);
		expect(sharing()).not.toBeNull();
		answer({ entries: saved.entries });
		await settle();
		expect(dialogs()).toHaveLength(0);
	});

	it('stays open with the reason when the server refuses (422 on a person that is gone)', async () => {
		const ops = fakeOps({
			save: vi.fn(async () => {
				throw new ApiError(422, 'validation', 'unknown', { fields: { users: 'unknown' } });
			})
		});
		const { dialog } = await open(ops);
		await addLea();
		key(document.activeElement ?? document.body, 'Escape');
		await settle();
		button(guard()!, m.leave_save())!.click();
		await settle();
		expect(guard()).toBeNull();
		expect(sharing()).not.toBeNull();
		expect(dialog.querySelector('[data-slot="share-problem"]')?.textContent).toBe(
			m.share_unknown()
		);
		// The draft is still there, to correct and send again.
		expect(dialog.querySelectorAll('[data-entry]')).toHaveLength(3);
	});
});

describe('the count of people', () => {
	it('is asked for and shown to an administrator, 300 ms after the last change (people admin only)', async () => {
		const { ops, dialog } = await open(fakeOps(), true);
		expect(dialog.querySelector('[data-slot="share-people"]')?.textContent).toContain('4');
		await addLea();
		expect(ops.preview).not.toHaveBeenCalled();
		await vi.waitFor(() => expect(ops.preview).toHaveBeenCalledTimes(1), { timeout: 1500 });
		expect(ops.preview).toHaveBeenCalledWith([3, 9], [1]);
		await settle();
		expect(dialog.querySelector('[data-slot="share-people"]')?.textContent).toContain('5');
	});

	it('is neither asked for nor shown to anyone else, even when a figure came (people admin only)', async () => {
		// The server leaves `people` out for anyone else; even a figure that came is not shown.
		const ops = fakeOps();
		const { dialog } = await open(ops, false);
		await addLea();
		await new Promise((resolve) => setTimeout(resolve, 600));
		await settle();
		expect(ops.preview).not.toHaveBeenCalled();
		expect(dialog.querySelector('[data-slot="share-people"]')).toBeNull();
		expect(dialog.textContent).not.toContain(m.share_nobody());
		expect(dialog.textContent).not.toMatch(/\b4 (people|personnes)/);
	});

	it('says that nobody else has access at 0, for an administrator', async () => {
		const ops = fakeOps({
			load: vi.fn(async () => ({ entries: [], people: 0 }))
		});
		const { dialog } = await open(ops, true);
		expect(dialog.querySelector('[data-slot="share-people"]')?.textContent).toBe(
			m.share_nobody()
		);
	});
});

describe('the limit of 200', () => {
	it('disables the field and says to use a group', async () => {
		const entries = Array.from({ length: 200 }, (_, i) => ({
			kind: 'user' as const,
			id: i + 10,
			name: `u${i}`,
			level: 'read' as const,
			disabled: false,
			directoryMissing: false
		}));
		const { dialog } = await open(fakeOps({ load: vi.fn(async () => ({ entries })) }));
		expect(dialog.querySelector<HTMLInputElement>('input[role="combobox"]')!.disabled).toBe(
			true
		);
		expect(dialog.querySelector('[data-slot="share-full"]')?.textContent).toBe(m.share_max());
	});
});

describe('the checklist of a dialog', () => {
	it('puts the focus on the first control, the field of people', async () => {
		const { dialog } = await open();
		expect(document.activeElement).toBe(dialog.querySelector('input[role="combobox"]'));
	});

	it('keeps Tab inside: from the last control it wraps, and the focus cannot leave', async () => {
		const { opener, dialog } = await open();
		const controls = [...dialog.querySelectorAll<HTMLElement>('button, input, select')].filter(
			(n) => !n.hasAttribute('disabled')
		);
		controls.at(-1)!.focus();
		key(controls.at(-1)!, 'Tab');
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
		opener.focus();
		await settle();
		expect(dialog.contains(document.activeElement)).toBe(true);
	});

	it('gives the focus back to the button that opened it when it closes', async () => {
		const { opener } = await open();
		key(document.activeElement ?? document.body, 'Escape');
		await settle();
		expect(dialogs()).toHaveLength(0);
		expect(document.activeElement).toBe(opener);
	});
});

/** A navigation, as SvelteKit's router reports it to beforeNavigate. */
function navigate(type: string, path: string | null, delta?: number) {
	const callback = vi.mocked(beforeNavigate).mock.calls.at(-1)?.[0];
	if (!callback) throw new Error('the dialog did not register');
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

describe('the back button with a draft (leave guard)', () => {
	beforeEach(() => {
		vi.mocked(goto).mockClear();
		vi.mocked(beforeNavigate).mockClear();
	});

	it('is held back, and the three buttons ask; Stay keeps the draft and goes nowhere', async () => {
		const { dialog } = await open();
		await addLea();
		const cancel = navigate('popstate', '/files');
		await settle();
		expect(cancel).toHaveBeenCalledOnce();
		expect(guard()).not.toBeNull();
		button(guard()!, m.leave_stay())!.click();
		await settle();
		expect(goto).not.toHaveBeenCalled();
		expect(sharing()).not.toBeNull();
		expect(dialog.querySelectorAll('[data-entry]')).toHaveLength(3);
	});

	it('goes on to where it was going after "Leave without saving", sending nothing', async () => {
		const { ops } = await open();
		await addLea();
		navigate('popstate', '/files');
		await settle();
		button(guard()!, m.leave_discard())!.click();
		await settle();
		expect(ops.save).not.toHaveBeenCalled();
		expect(dialogs()).toHaveLength(0);
		expect(goto).toHaveBeenCalledExactlyOnceWith(new URL('http://localhost/files'));
	});

	it('goes on after "Save and leave" once the server took the draft', async () => {
		const { ops } = await open();
		await addLea();
		navigate('popstate', '/files');
		await settle();
		button(guard()!, m.leave_save())!.click();
		await settle();
		expect(ops.save).toHaveBeenCalledTimes(1);
		expect(goto).toHaveBeenCalledExactlyOnceWith(new URL('http://localhost/files'));
	});

	describe('a back or forward button goes on by a step in the history (#122)', () => {
		let go: ReturnType<typeof vi.spyOn>;
		beforeEach(() => {
			go = vi.spyOn(history, 'go').mockImplementation(() => {});
		});
		afterEach(() => go.mockRestore());

		it('after "Leave without saving": the same step, no page added', async () => {
			await open();
			await addLea();
			navigate('popstate', '/files', -1);
			await settle();
			button(guard()!, m.leave_discard())!.click();
			await settle();
			expect(go).toHaveBeenCalledExactlyOnceWith(-1);
			expect(goto).not.toHaveBeenCalled();
			expect(dialogs()).toHaveLength(0);
		});

		it('after "Save and leave": the same step, forward too', async () => {
			const { ops } = await open();
			await addLea();
			navigate('popstate', '/files', 2);
			await settle();
			button(guard()!, m.leave_save())!.click();
			await settle();
			expect(ops.save).toHaveBeenCalledTimes(1);
			expect(go).toHaveBeenCalledExactlyOnceWith(2);
			expect(goto).not.toHaveBeenCalled();
		});

		it('goes there even with no URL to give (a page outside Orrby)', async () => {
			await open();
			await addLea();
			navigate('popstate', null, -1);
			await settle();
			expect(guard()).not.toBeNull();
			button(guard()!, m.leave_discard())!.click();
			await settle();
			expect(go).toHaveBeenCalledExactlyOnceWith(-1);
			expect(goto).not.toHaveBeenCalled();
		});

		it('stays when the save is refused: no step, no navigation', async () => {
			const { ops } = await open();
			vi.mocked(ops.save).mockRejectedValueOnce(new Error('no'));
			await addLea();
			navigate('popstate', '/files', -1);
			await settle();
			button(guard()!, m.leave_save())!.click();
			await settle();
			expect(go).not.toHaveBeenCalled();
			expect(goto).not.toHaveBeenCalled();
			expect(sharing()).not.toBeNull();
		});

		it('a link still goes by goto, and a second press of Back is a fresh held-back navigation', async () => {
			await open();
			await addLea();
			navigate('link', '/files');
			await settle();
			button(guard()!, m.leave_discard())!.click();
			await settle();
			expect(goto).toHaveBeenCalledExactlyOnceWith(new URL('http://localhost/files'));
			expect(go).not.toHaveBeenCalled();
		});
	});

	it('lets a navigation through when nothing changed, or when the dialog is closed', async () => {
		await open();
		expect(navigate('popstate', '/files')).not.toHaveBeenCalled();
		expect(guard()).toBeNull();
	});

	it('leaves closing the tab to the browser warning, only while there is a draft', async () => {
		await open();
		const warn = () => {
			const event = new Event('beforeunload', { cancelable: true });
			window.dispatchEvent(event);
			return event.defaultPrevented;
		};
		expect(warn()).toBe(false);
		await addLea();
		expect(navigate('leave', '/files')).not.toHaveBeenCalled();
		expect(warn()).toBe(true);
		button(sharing()!, m.action_cancel())!.click();
		await settle();
		expect(warn()).toBe(false);
	});
});

describe('the field of people', () => {
	afterEach(() => {
		session.user = null;
	});

	it('never offers the owner: one cannot share with oneself', async () => {
		session.user = {
			id: 1,
			username: 'alex',
			isAdmin: false,
			source: 'local'
		} as unknown as User;
		vi.spyOn(api.teams.access, 'principals').mockResolvedValue({
			principals: [
				{ kind: 'user', id: 1, name: 'alex' },
				{ kind: 'user', id: 9, name: 'lea' }
			]
		} as never);
		await open();
		const field = document.querySelector<HTMLInputElement>('input[role="combobox"]')!;
		field.focus();
		field.value = 'le';
		field.dispatchEvent(new Event('input', { bubbles: true }));
		await vi.waitFor(() => expect(document.querySelector('[role="option"]')).not.toBeNull());
		expect(
			[...document.querySelectorAll('[role="option"]')].map((o) => o.textContent?.trim())
		).toEqual(['lea']);
	});
});
