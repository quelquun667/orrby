import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { beforeNavigate, goto } from '$app/navigation';
import { api } from '#lib/api/index.ts';
import { mockGroups } from '#lib/api/mock-teams/groups.ts';
import type { GroupsApi } from '#lib/api/teams/groups.ts';
import type { User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import LeaveGuard from '#lib/forms/LeaveGuard.svelte';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import GroupsPage from './+page.svelte';
import SpacesPage from '../spaces/+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/admin/groups') } }));

/*
 * Administration > Groups and > Team spaces (#272), mounted for real over
 * the mock of api.teams.groups: nothing is sent before "Save" (the pending
 * count is what the save bar and the leave window with 3 buttons read), the
 * delete windows (focus in, Enter confirms, focus back to the row's
 * button), the restore, the plural, the member search, the directory group.
 */
const people = [
	{ id: 1, username: 'admin', isAdmin: true, disabled: false, source: 'local' },
	{ id: 2, username: 'alex', isAdmin: false, disabled: false, source: 'local' }
] as unknown as User[];

let mounted: object[] = [];
let mock: GroupsApi;
let calls: string[];

async function settle() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

beforeEach(() => {
	overwriteGetLocale(() => 'fr');
	calls = [];
	session.user = people[0] as User;
	vi.mocked(goto).mockClear();
	mock = mockGroups({
		delay: async () => {},
		now: () => Date.UTC(2026, 10, 25),
		users: () => people,
		signedIn: () => people[0],
		admin: () => people[0]
	});
	for (const name of Object.keys(mock) as (keyof GroupsApi)[]) {
		vi.spyOn(api.teams.groups, name).mockImplementation(((...args: never[]) => {
			calls.push(name);
			return (mock[name] as (...a: never[]) => Promise<unknown>)(...args);
		}) as never);
	}
	vi.spyOn(api, 'listUsers').mockResolvedValue({ users: people } as never);
});

afterEach(() => {
	for (const instance of mounted) void unmount(instance);
	mounted = [];
	pending.settleWaiting(false);
	pending.discard();
	session.user = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

const button = (text: string) =>
	[...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === text)!;
const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]');
const writes = () => calls.filter((c) => !/^(list|get)/.test(c));

function typeInto(input: HTMLInputElement, value: string) {
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

describe('Groups page', () => {
	it('lists the groups in one request, with the plural and the directory group', async () => {
		mounted.push(mount(GroupsPage, { target: document.body }));
		await settle();
		expect(calls).toEqual(['listGroups']);
		const text = document.body.textContent ?? '';
		expect(text).toContain('1 membre ·');
		expect(text).toContain('2 membres');
		// The directory group is not deleted.
		const ad = document.querySelector<HTMLButtonElement>('#group-delete-g3')!;
		expect(ad.disabled).toBe(true);
	});

	it('reads a group when opened and shows its access; members wait for Save', async () => {
		mounted.push(mount(GroupsPage, { target: document.body }));
		await settle();
		const toggle = document.querySelector<HTMLButtonElement>(
			'[aria-controls="group-panel-g1"]'
		)!;
		toggle.click();
		await settle();
		expect(calls.filter((c) => c === 'getGroup')).toHaveLength(1);
		const panel = document.querySelector('#group-panel-g1')!;
		expect(panel.textContent).toContain('RH');
		expect(panel.textContent).toContain('Modification');
		const search = document.querySelector<HTMLInputElement>('#group-search-g1')!;
		typeInto(search, 'ALEX');
		await settle();
		expect(panel.textContent).toContain('alex est déjà membre de ce groupe.');
		typeInto(search, 'adm');
		search.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
		await settle();
		expect(pending.count).toBe(1);
		expect(writes()).toEqual([]);
		await pending.save();
		await settle();
		expect(writes()).toEqual(['updateGroup']);
		expect((await mock.getGroup(1)).members.map((x) => x.id)).toEqual([1, 2]);
	});

	it('asks before deleting a group, then waits for Save', async () => {
		mounted.push(mount(GroupsPage, { target: document.body }));
		await settle();
		const del = document.querySelector<HTMLButtonElement>('#group-delete-g2')!;
		del.focus();
		del.click();
		await settle();
		expect(dialog()?.textContent).toContain('Ses membres perdent les accès');
		expect(dialog()?.contains(document.activeElement)).toBe(true);
		dialog()!.querySelector('form')!.requestSubmit();
		await settle();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(del);
		expect(del.getAttribute('aria-pressed')).toBe('true');
		expect(pending.count).toBe(1);
		expect(writes()).toEqual([]);
		pending.discard();
		await settle();
		expect(pending.count).toBe(0);
	});
});

describe('Team spaces page', () => {
	it('says the administrators reach every space', async () => {
		mounted.push(mount(SpacesPage, { target: document.body }));
		await settle();
		expect(document.body.textContent).toContain(
			'Les administrateurs ont accès à tous les espaces d’équipe.'
		);
	});

	it('deletes only once the name is typed again, whatever the case', async () => {
		mounted.push(mount(SpacesPage, { target: document.body }));
		await settle();
		const del = document.querySelector<HTMLButtonElement>('#space-delete-s501')!;
		del.focus();
		del.click();
		await settle();
		const input = dialog()!.querySelector<HTMLInputElement>('input')!;
		expect(document.activeElement).toBe(input);
		const confirm = [...dialog()!.querySelectorAll('button')].find(
			(b) => b.getAttribute('type') === 'submit'
		)!;
		typeInto(input, 'R');
		expect(confirm.disabled).toBe(true);
		typeInto(input, ' rh ');
		expect(confirm.disabled).toBe(false);
		dialog()!.querySelector('form')!.requestSubmit();
		await settle();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(del);
		expect(del.textContent?.trim()).toBe('Supprimer');
		expect(del.getAttribute('aria-pressed')).toBe('true');
		expect(writes()).toEqual([]);
		await pending.save();
		await settle();
		expect(writes()).toEqual(['deleteTeamSpace']);
	});

	it('restores a deleted space on Save', async () => {
		mounted.push(mount(SpacesPage, { target: document.body }));
		await settle();
		const restore = button('Restaurer');
		restore.click();
		flushSync();
		expect(restore.getAttribute('aria-pressed')).toBe('true');
		expect(restore.textContent?.trim()).toBe('Restaurer');
		expect(pending.count).toBe(1);
		await pending.save();
		await settle();
		expect(writes()).toEqual(['restoreTeamSpace']);
		expect(document.body.textContent).not.toContain('Espaces supprimés');
	});
});

// Tab staying inside a window is not checked here: jsdom has no layout, so
// the focus trap of the dialog (bits-ui) finds nothing tabbable and a synthetic
// Tab goes nowhere. The window is the shared Dialog, as AddonRemoveDialog.

/** A click on a link of the app, as SvelteKit's router reports it to beforeNavigate. */
async function clickLink(path: string) {
	const callback = vi.mocked(beforeNavigate).mock.calls.at(-1)?.[0];
	if (!callback) throw new Error('the leave guard did not register');
	const cancel = vi.fn();
	callback({
		type: 'link',
		from: { url: new URL('http://localhost/admin/groups') },
		to: { url: new URL(`http://localhost${path}`) },
		willUnload: false,
		cancel
	} as unknown as Parameters<typeof callback>[0]);
	await settle();
	return cancel;
}

describe('leaving the Groups page with a change waiting for Save', () => {
	async function withPendingDelete() {
		mounted.push(mount(LeaveGuard, { target: document.body }));
		mounted.push(mount(GroupsPage, { target: document.body }));
		await settle();
		document.querySelector<HTMLButtonElement>('#group-delete-g2')!.click();
		await settle();
		dialog()!.querySelector('form')!.requestSubmit();
		await settle();
		expect(pending.count).toBe(1);
	}
	const leaveButton = (label: string) =>
		[...dialog()!.querySelectorAll('button')].find((b) => b.textContent?.trim() === label)!;

	it('opens the window with its three buttons, the focus on "Stay"', async () => {
		await withPendingDelete();
		const cancel = await clickLink('/files');
		expect(cancel).toHaveBeenCalledOnce();
		const labels = [...dialog()!.querySelectorAll('button')]
			.map((b) => b.textContent?.trim() ?? '')
			.filter((t) => t === m.leave_stay() || t === m.leave_discard() || t === m.leave_save());
		expect(labels).toHaveLength(3);
		await vi.waitFor(() =>
			expect(document.activeElement?.textContent?.trim()).toBe(m.leave_stay())
		);
		leaveButton(m.leave_stay()).click();
		await settle();
		expect(writes()).toEqual([]);
		expect(goto).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);
	});

	it('"Leave without saving" sends nothing and goes on', async () => {
		await withPendingDelete();
		await clickLink('/files');
		leaveButton(m.leave_discard()).click();
		await settle();
		expect(writes()).toEqual([]);
		expect(pending.count).toBe(0);
		expect(goto).toHaveBeenCalledWith(new URL('http://localhost/files'));
	});

	it('"Save and leave" sends the change, then goes on', async () => {
		await withPendingDelete();
		await clickLink('/files');
		leaveButton(m.leave_save()).click();
		await settle();
		expect(writes()).toEqual(['deleteGroup']);
		expect(goto).toHaveBeenCalledWith(new URL('http://localhost/files'));
	});
});
