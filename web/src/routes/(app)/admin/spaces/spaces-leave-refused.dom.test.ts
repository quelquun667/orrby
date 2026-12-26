import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { beforeNavigate, goto } from '$app/navigation';
import { api, ApiError } from '#lib/api/index.ts';
import { mockGroups } from '#lib/api/mock-teams/groups.ts';
import type { GroupsApi } from '#lib/api/teams/groups.ts';
import type { User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import LeaveGuard from '#lib/forms/LeaveGuard.svelte';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import SpacesPage from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/admin/spaces') } }));

/*
 * A refusal that empties the list must still keep the person on the Team spaces
 * page (1.13.1). A space is deleted here while someone else deleted it first:
 * the server refuses, the page reads the list again, the space is gone and the
 * count falls to 0. Leaving while the save runs, and "Save and leave", used to
 * read that 0 as "all saved" and went on: the message was never seen.
 */
const people = [
	{ id: 1, username: 'admin', isAdmin: true, disabled: false, source: 'local' },
	{ id: 2, username: 'alex', isAdmin: false, disabled: false, source: 'local' }
] as unknown as User[];

let mounted: object[] = [];
let mock: GroupsApi;
let open: () => void = () => {};

async function settle() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]');
const refusal = () => document.querySelector<HTMLElement>('[data-save-refusal]');
const buttonOf = (root: ParentNode, label: string) =>
	[...root.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);

function navigate(path: string) {
	const callback = vi.mocked(beforeNavigate).mock.calls.at(-1)?.[0];
	if (!callback) throw new Error('the leave guard did not register');
	const cancel = vi.fn();
	callback({
		type: 'link',
		from: { url: new URL('http://localhost/admin/spaces') },
		to: { url: new URL(`http://localhost${path}`) },
		willUnload: false,
		cancel
	} as unknown as Parameters<typeof callback>[0]);
	return cancel;
}

/** The page with the delete of a space chosen and not saved; the server then refuses it, the space being gone. */
async function deletePending() {
	let gate!: () => void;
	const opened = new Promise<void>((resolve) => (gate = resolve));
	open = gate;
	let held = false;
	let purged = false;
	mock = mockGroups({
		delay: async () => {},
		now: () => Date.UTC(2026, 10, 25),
		users: () => people,
		signedIn: () => people[0],
		admin: () => people[0]
	});
	for (const name of Object.keys(mock) as (keyof GroupsApi)[]) {
		vi.spyOn(api.teams.groups, name).mockImplementation(((...args: never[]) =>
			(mock[name] as (...a: never[]) => Promise<unknown>)(...args)) as never);
	}
	vi.spyOn(api.teams.groups, 'deleteTeamSpace').mockImplementation(async (id, body) => {
		if (held) await opened;
		await mock.deleteTeamSpace(id, body);
		purged = true;
		throw new ApiError(404, 'not_found', 'gone');
	});
	// Gone for good: the list no longer carries the space, not even as deleted.
	vi.spyOn(api.teams.groups, 'listTeamSpaces').mockImplementation(async () => {
		const list = await mock.listTeamSpaces();
		return purged ? { ...list, spaces: list.spaces.filter((x) => x.id !== 501) } : list;
	});
	vi.spyOn(api, 'listUsers').mockResolvedValue({ users: people } as never);
	mounted.push(mount(LeaveGuard, { target: document.body }));
	mounted.push(mount(SpacesPage, { target: document.body }));
	await settle();
	document.querySelector<HTMLButtonElement>('#space-delete-s501')!.click();
	await settle();
	const input = dialog()!.querySelector<HTMLInputElement>('input')!;
	input.value = 'rh';
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
	dialog()!.querySelector('form')!.requestSubmit();
	await settle();
	expect(pending.count).toBe(1);
	held = true;
}

beforeAll(async () => {
	await import('#lib/forms/LeaveDialog.svelte');
});

beforeEach(() => {
	overwriteGetLocale(() => 'fr');
	session.user = people[0] as User;
	vi.mocked(goto).mockClear();
	vi.mocked(beforeNavigate).mockClear();
});

afterEach(() => {
	open();
	for (const instance of mounted) void unmount(instance);
	mounted = [];
	pending.settleWaiting(false);
	pending.discard();
	session.user = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	overwriteGetLocale(() => 'en');
});

describe('a refused delete that empties the Team spaces list', () => {
	it('leaving while the save runs: the person stays, the message is shown and has the focus', async () => {
		await deletePending();
		buttonOf(document.body, m.action_save())!.click();
		await settle();
		expect(pending.saving).toBe(true);
		navigate('/files');
		await settle();
		expect(dialog()!.textContent).toContain(m.leave_saving_title());
		open();
		await settle();
		expect(pending.count).toBe(0);
		expect(goto).not.toHaveBeenCalled();
		expect(dialog()).toBeNull();
		expect(refusal()).not.toBeNull();
		expect(document.activeElement).toBe(refusal());
	});

	it('"Save and leave": the person stays, the message is shown and has the focus', async () => {
		await deletePending();
		navigate('/files');
		await settle();
		expect(dialog()!.textContent).toContain(m.leave_title());
		buttonOf(dialog()!, m.leave_save())!.click();
		await settle();
		open();
		await settle();
		expect(pending.count).toBe(0);
		expect(goto).not.toHaveBeenCalled();
		expect(refusal()).not.toBeNull();
		expect(document.activeElement).toBe(refusal());
	});
});
