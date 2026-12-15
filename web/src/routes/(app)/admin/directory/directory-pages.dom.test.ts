import { flushSync, mount, unmount } from 'svelte';
import { toast } from 'svelte-sonner';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { DirectoryConflict, User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import ToLink from './+page.svelte';
import Users from '#lib/forms/UsersPageHost.test-host.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/admin/directory') } }));

/*
 * Administration > Users > To link, and the Users page with a directory
 * (#306), mounted for real over spies on the client. Nothing is sent before
 * "Save" (`pending.save`); a name that changed meanwhile (409
 * `conflict_stale`) is told and read again; the Users page filters the
 * people gone from the directory and badges them.
 */
let instance: object | null = null;

async function settle() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

const conflict = (id: number, fields: Partial<DirectoryConflict> = {}): DirectoryConflict => ({
	id,
	kind: 'user',
	source: 'ldap',
	wantedName: `sami${id}`,
	local: { id: 10 + id, name: `sami${id}`, isAdmin: false },
	foundAt: '2026-11-26T08:00:00Z',
	ignored: false,
	...fields
});

const button = (text: string, within: ParentNode = document) =>
	[...within.querySelectorAll('button')].find((b) => b.textContent?.trim() === text)!;
const row = (id: number) => document.querySelector<HTMLElement>(`[data-conflict="${id}"]`)!;
const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]')!;
const calls = () => vi.mocked(api.directory.decideConflict).mock.calls;

beforeEach(() => {
	overwriteGetLocale(() => 'fr');
	session.user = { id: 1, username: 'admin', isAdmin: true } as User;
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	pending.discard();
	session.user = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	overwriteGetLocale(() => 'en');
});

async function openToLink(list: DirectoryConflict[]) {
	vi.spyOn(api.directory, 'listConflicts').mockResolvedValue({ conflicts: list });
	vi.spyOn(api.directory, 'decideConflict').mockResolvedValue();
	instance = mount(ToLink, { target: document.body });
	await settle();
}

describe('the To link page', () => {
	it('links, renames and ignores only on Save, one call per name', async () => {
		await openToLink([conflict(1), conflict(2), conflict(3)]);
		button(m.directory_action_link(), row(1)).click();
		await settle();
		dialog().querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
		await settle();
		button(m.directory_action_rename(), row(2)).click();
		await settle();
		const field = dialog().querySelector<HTMLInputElement>('#directory-rename')!;
		field.value = 'sami-b';
		field.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		dialog().querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
		await settle();
		button(m.directory_action_ignore(), row(3)).click();
		await settle();
		dialog().querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
		await settle();
		expect(calls()).toHaveLength(0);
		expect(pending.count).toBe(3);
		await pending.save();
		expect(calls()).toEqual([
			[1, { kind: 'link' }],
			[2, { kind: 'rename', name: 'sami-b' }],
			[3, { kind: 'ignore' }]
		]);
	});

	it('refuses a rename to a name that is taken, before any call', async () => {
		await openToLink([conflict(1), conflict(2)]);
		button(m.directory_action_rename(), row(1)).click();
		await settle();
		const field = dialog().querySelector<HTMLInputElement>('#directory-rename')!;
		field.value = 'SAMI2';
		field.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		dialog().querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
		await settle();
		expect(dialog().textContent).toContain(m.directory_rename_taken());
		expect(pending.count).toBe(0);
	});

	it('wants the administrator name typed before it links one', async () => {
		await openToLink([
			conflict(1, { local: { id: 11, name: 'Alex', isAdmin: true }, wantedName: 'alex' })
		]);
		button(m.directory_action_link(), row(1)).click();
		await settle();
		const submit = dialog().querySelector<HTMLButtonElement>('button[type="submit"]')!;
		expect(submit.disabled).toBe(true);
		const field = dialog().querySelector<HTMLInputElement>('#directory-confirm')!;
		field.value = 'Alex';
		field.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		expect(submit.disabled).toBe(false);
		submit.click();
		await settle();
		await pending.save();
		expect(calls()).toEqual([[1, { kind: 'link', confirmName: 'Alex' }]]);
	});

	it('tells a name that changed meanwhile (409 conflict_stale) and reads the list again', async () => {
		await openToLink([conflict(1)]);
		vi.mocked(api.directory.decideConflict).mockRejectedValue(
			new ApiError(409, 'conflict_stale', 'changed')
		);
		const error = vi.spyOn(toast, 'error').mockReturnValue(1);
		button(m.directory_action_ignore(), row(1)).click();
		await settle();
		dialog().querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
		await settle();
		await pending.save();
		await settle();
		expect(error).toHaveBeenCalled();
		expect(vi.mocked(api.directory.listConflicts).mock.calls.length).toBeGreaterThan(1);
		// The decision on a name that changed is dropped, not kept for the next Save.
		expect(pending.count).toBe(0);
	});
});

const person = (id: number, fields: Partial<User> = {}): User =>
	({
		id,
		username: `u${id}`,
		isAdmin: false,
		source: 'local',
		usedBytes: 0,
		createdAt: '2026-11-01T00:00:00Z',
		disabled: false,
		...fields
	}) as User;

describe('the Users page with a directory', () => {
	async function openUsers(users: User[], conflicts: DirectoryConflict[] = []) {
		vi.spyOn(api, 'listUsers').mockResolvedValue({ users } as never);
		vi.spyOn(api, 'adminSettings').mockRejectedValue(new Error('not needed'));
		vi.spyOn(api.directory, 'listConflicts').mockResolvedValue({ conflicts });
		instance = mount(Users, { target: document.body });
		await settle();
	}
	const names = () =>
		[...document.querySelectorAll('tbody tr')]
			.map((tr) => tr.querySelector('td')?.textContent?.trim().replace(/\s+/g, ' ') ?? '')
			.join('|');

	it('filters the people gone from the directory and badges them', async () => {
		await openUsers([
			person(1, { username: 'admin', isAdmin: true }),
			person(2, {
				username: 'noa',
				source: 'ldap',
				directoryMissingSince: '2026-10-01T00:00:00Z'
			}),
			person(3, { username: 'alexandre', source: 'ldap' })
		]);
		expect(names()).toContain('noa');
		expect(names()).toContain(m.users_badge_gone());
		const filter = document.querySelector('[data-users-filter]')!;
		button(m.users_filter_gone(), filter).click();
		await settle();
		expect(names()).toContain('noa');
		expect(names()).not.toContain('alexandre');
		expect(names()).not.toContain('admin');
	});

	it('shows no filter without a directory account, and the notice of the names to link', async () => {
		await openUsers([person(1, { username: 'admin', isAdmin: true })], [conflict(1)]);
		expect(document.querySelector('[data-users-filter]')).toBeNull();
		expect(document.querySelector('[data-to-link]')!.textContent).toContain(
			m.directory_notice({ count: 1 })
		);
	});

	it('says the rescue administrator is one, only while it is the single local one', async () => {
		await openUsers([person(1, { username: 'admin', isAdmin: true })]);
		expect(names()).toContain(m.users_badge_rescue());
	});

	it('says on the page why "Link" is off, not only in a tooltip (a phone has none)', async () => {
		session.addons = [{ id: 'entra', state: 'added' }] as typeof session.addons;
		await openToLink([conflict(1), conflict(2, { source: 'oidc' })]);
		const link = button(m.directory_action_link(), row(1));
		expect(link.disabled).toBe(true);
		expect(row(1).querySelector('[data-link-removed]')!.textContent!.trim()).toBe(
			m.conflict_directory_removed()
		);
		expect(row(2).querySelector('[data-link-removed]')).toBeNull();
		session.addons = [];
	});
});
