import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { beforeNavigate, goto } from '$app/navigation';
import { api, ApiError } from '#lib/api/index.ts';
import type { DirectoryConflict, User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import LeaveGuard from '#lib/forms/LeaveGuard.svelte';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import ToLink from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/admin/directory') } }));

/*
 * A refusal that leaves nothing pending must still keep the person on the To
 * link page (1.13.1). The server says 409 `conflict_stale` (the name changed
 * meanwhile): the decision is dropped, the list is read again and the count
 * falls to 0, but the row stays with its message. Leaving while the save runs,
 * and "Save and leave", used to read that 0 as "all saved" and went on: the
 * message was never seen.
 */
let mounted: object[] = [];
let open: () => void = () => {};

async function settle() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

const conflict: DirectoryConflict = {
	id: 1,
	kind: 'user',
	source: 'ldap',
	wantedName: 'sami1',
	local: { id: 11, name: 'sami1', isAdmin: false },
	foundAt: '2026-11-26T08:00:00Z',
	ignored: false
};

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
		from: { url: new URL('http://localhost/admin/directory') },
		to: { url: new URL(`http://localhost${path}`) },
		willUnload: false,
		cancel
	} as unknown as Parameters<typeof callback>[0]);
	return cancel;
}

/** The page with the ignoring of a name chosen and not saved; the server then says the name changed. */
async function decisionPending() {
	let gate!: () => void;
	const opened = new Promise<void>((resolve) => (gate = resolve));
	open = gate;
	let held = false;
	vi.spyOn(api.directory, 'listConflicts').mockResolvedValue({ conflicts: [conflict] });
	vi.spyOn(api.directory, 'decideConflict').mockImplementation(async () => {
		if (held) await opened;
		throw new ApiError(409, 'conflict_stale', 'changed');
	});
	mounted.push(mount(LeaveGuard, { target: document.body }));
	mounted.push(mount(ToLink, { target: document.body }));
	await settle();
	buttonOf(document.body, m.directory_action_ignore())!.click();
	await settle();
	dialog()!.querySelector<HTMLButtonElement>('button[type="submit"]')!.click();
	await settle();
	expect(pending.count).toBe(1);
	held = true;
}

beforeAll(async () => {
	await import('#lib/forms/LeaveDialog.svelte');
});

beforeEach(() => {
	overwriteGetLocale(() => 'fr');
	session.user = { id: 1, username: 'admin', isAdmin: true } as User;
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

describe('a stale refusal that leaves nothing pending on the To link page', () => {
	it('leaving while the save runs: the person stays, the message is shown and has the focus', async () => {
		await decisionPending();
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
		await decisionPending();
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
