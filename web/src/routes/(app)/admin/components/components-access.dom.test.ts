import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { AddonAccess, AdminAddon, AdminAddonsResponse, User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import LeaveGuard from '#lib/forms/LeaveGuard.svelte';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Page from './+page.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/admin/components') } }));

/*
 * Administration > Components with "Who can use it" (#78), mounted for real
 * over spies on the client. A component with no rule says "Everyone" and
 * "Save" sends nothing for it; the lists are sent BEFORE the adds, so a
 * component added with a list is never open to everyone; leaving with only
 * a list changed asks with three buttons.
 */
let instance: object | null = null;
let guard: object | null = null;

const everyone: AddonAccess = { everyone: true, users: [], groups: [], people: 5 };

function addon(id: string, patch: Partial<AdminAddon> = {}): AdminAddon {
	return {
		id,
		nameKey: `addon_${id}_name`,
		descriptionKey: `addon_${id}_description`,
		version: '1.0.0',
		state: 'added',
		lastError: null,
		idleCost: { memoryBytes: 0, tasks: 0 },
		needsTools: false,
		addedAt: '2026-12-01T10:00:00Z',
		audience: 'people',
		access: everyone,
		...patch
	};
}

const list = (): AdminAddonsResponse => ({
	addons: [
		addon('ldap', { audience: 'server', access: null }),
		addon('notes'),
		addon('reminders', { state: null, addedAt: null })
	],
	toolsAvailable: true,
	toolsChecking: false,
	toolsUnneeded: false
});

let applyAddons: ReturnType<typeof vi.spyOn>;
let saveAddonAccess: ReturnType<typeof vi.spyOn>;

async function settle() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

beforeEach(async () => {
	overwriteGetLocale(() => 'fr');
	session.user = { id: 1, username: 'admin', isAdmin: true } as User;
	vi.spyOn(api, 'adminAddons').mockResolvedValue(list());
	vi.spyOn(api, 'previewAddonAccess').mockResolvedValue({ people: 2, includesYou: true });
	vi.spyOn(session, 'refreshAddons').mockResolvedValue(true);
	applyAddons = vi.spyOn(api, 'applyAddons').mockResolvedValue(list());
	saveAddonAccess = vi.spyOn(api, 'saveAddonAccess').mockImplementation(async (id) => ({
		id,
		access: everyone
	}));
	instance = mount(Page, { target: document.body });
	await settle();
});

afterEach(() => {
	if (guard) void unmount(guard);
	if (instance) void unmount(instance);
	guard = instance = null;
	pending.discard();
	pending.settleWaiting(false);
	session.user = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	overwriteGetLocale(() => 'en');
});

const card = (id: string) => document.querySelector<HTMLElement>(`[data-addon="${id}"]`)!;
const block = (id: string) => card(id).querySelector<HTMLElement>('[data-access]');
const radios = (id: string) => [
	...card(id).querySelectorAll<HTMLInputElement>('input[type="radio"]')
];

async function chooseList(id: string) {
	radios(id)[1].click();
	await settle();
}

async function add(id: string) {
	card(id).querySelector<HTMLButtonElement>('button')!.click();
	await settle();
}

describe('Administration > Components, who can use each component', () => {
	it('starts every component of the people at Everyone, and the server components have no block', () => {
		expect(block('notes')).not.toBeNull();
		expect(radios('notes').map((r) => r.checked)).toEqual([true, false]);
		expect(card('notes').textContent).toContain(m.users_filter_all());
		expect(block('ldap')).toBeNull();
		// Not added yet: no block before it is being added.
		expect(card('reminders')).not.toBeNull();
		expect(block('reminders')).toBeNull();
	});

	it('sends no PUT when Save changes nothing', async () => {
		await pending.save();
		await settle();
		expect(saveAddonAccess).not.toHaveBeenCalled();
		expect(applyAddons).not.toHaveBeenCalled();
	});

	it('shows the block on a card being added, and sends its list BEFORE the add', async () => {
		await add('reminders');
		expect(block('reminders')).not.toBeNull();
		await chooseList('reminders');
		await chooseList('notes');

		await pending.save();
		await settle();

		expect(saveAddonAccess.mock.calls.map((c: unknown[]) => c[0])).toEqual([
			'notes',
			'reminders'
		]);
		expect(saveAddonAccess).toHaveBeenCalledWith('reminders', {
			everyone: false,
			users: [],
			groups: []
		});
		expect(applyAddons).toHaveBeenCalledTimes(1);
		const lastList = Math.max(...saveAddonAccess.mock.invocationCallOrder);
		expect(lastList).toBeLessThan(applyAddons.mock.invocationCallOrder[0]);
	});

	it('adds nothing when a list is refused: its card says why, and the choices stay', async () => {
		await add('reminders');
		await chooseList('reminders');
		saveAddonAccess.mockRejectedValueOnce(
			new ApiError(422, 'validation', 'Some fields are invalid.', {
				fields: { groups: 'unknown' }
			})
		);

		await pending.save();
		await settle();

		expect(applyAddons).not.toHaveBeenCalled();
		expect(card('reminders').querySelector('[data-refusal]')?.textContent).toContain(
			m.addons_access_err_unknown()
		);
		expect(document.querySelector('[data-failure="access"]')?.textContent).toContain(
			m.addons_save_access()
		);
		// Still pending: nothing was lost.
		expect(pending.count).toBe(2);
	});

	it('asks with three buttons when only a list changed, and "Save and leave" saves it', async () => {
		guard = mount(LeaveGuard, { target: document.body });
		await chooseList('notes');
		expect(pending.count).toBe(1);

		const leave = vi.fn();
		pending.askBeforeLeaving(leave);
		await settle();

		const labels = [...document.querySelectorAll('[role="dialog"] button')].map((b) =>
			b.textContent?.trim()
		);
		expect(labels).toEqual([m.leave_stay(), m.leave_discard(), m.leave_save()]);
		expect(leave).not.toHaveBeenCalled();
	});

	it('drops the draft when the changes are discarded', async () => {
		await chooseList('notes');
		expect(radios('notes')[1].checked).toBe(true);
		pending.discard();
		await settle();
		expect(radios('notes')[0].checked).toBe(true);
		expect(pending.count).toBe(0);
	});

	it('drops the draft of a card whose component is removed: only the removal is pending', async () => {
		await chooseList('notes');
		expect(pending.count).toBe(1);
		const name = m.addon_notes_name();
		card('notes')
			.querySelector<HTMLButtonElement>(
				`button[aria-label="${m.addons_action_remove_named({ name })}"]`
			)!
			.click();
		await settle();
		document.querySelector<HTMLButtonElement>('[role="dialog"] button[type="submit"]')!.click();
		await settle();
		// The removal counts, the list of the removed component does not.
		expect(pending.count).toBe(1);
		await pending.save();
		await settle();
		expect(saveAddonAccess).not.toHaveBeenCalled();
		expect(applyAddons).toHaveBeenCalledTimes(1);
	});

	it('cancelling an add drops its list draft: Save sends no list for a component never added (W-1)', async () => {
		await add('reminders');
		await chooseList('reminders');
		expect(pending.count).toBe(2);
		undo('reminders');
		expect(block('reminders')).toBeNull();
		expect(pending.count).toBe(0);

		await pending.save();
		await settle();
		expect(saveAddonAccess).not.toHaveBeenCalled();
		expect(applyAddons).not.toHaveBeenCalled();
	});

	it('cancelling an add and adding it again starts from "Everyone", as a card never touched', async () => {
		await add('reminders');
		await chooseList('reminders');
		undo('reminders');
		await add('reminders');
		expect(radios('reminders').map((r) => r.checked)).toEqual([true, false]);
		expect(pending.count).toBe(1);
	});

	it('reads the menu again after a list is saved, even when no component is added or removed (W-2)', async () => {
		await chooseList('notes');
		await pending.save();
		await settle();
		expect(saveAddonAccess).toHaveBeenCalledTimes(1);
		expect(applyAddons).not.toHaveBeenCalled();
		expect(session.refreshAddons).toHaveBeenCalledTimes(1);
	});

	it('reads the menu again when one list went through and a later one was refused (W-2)', async () => {
		await add('reminders');
		await chooseList('notes');
		await chooseList('reminders');
		saveAddonAccess
			.mockImplementationOnce(async (id: string) => ({ id, access: everyone }))
			.mockRejectedValueOnce(new ApiError(500, 'internal', 'Internal error.'));
		await pending.save();
		await settle();
		expect(saveAddonAccess).toHaveBeenCalledTimes(2);
		expect(session.refreshAddons).toHaveBeenCalledTimes(1);
	});

	it('does not read the menu again when no list went through (W-2)', async () => {
		await chooseList('notes');
		saveAddonAccess.mockRejectedValueOnce(new ApiError(500, 'internal', 'Internal error.'));
		await pending.save();
		await settle();
		expect(session.refreshAddons).not.toHaveBeenCalled();
	});

	it('gives the entries back when "Everyone" and then "chosen" are clicked, and after an Undo of a removal (W-4)', async () => {
		vi.spyOn(api.teams.access, 'principals').mockResolvedValue({
			principals: [{ kind: 'group', id: 2, name: 'Compta' }]
		});
		await chooseList('notes');
		const field = card('notes').querySelector<HTMLInputElement>('input[role="combobox"]')!;
		field.focus();
		await settle();
		card('notes').querySelector<HTMLElement>('[role="option"]')!.click();
		await settle();
		expect(card('notes').querySelectorAll('[data-entry]')).toHaveLength(1);

		radios('notes')[0].click();
		await settle();
		radios('notes')[1].click();
		await settle();
		expect(card('notes').querySelectorAll('[data-entry]')).toHaveLength(1);
		expect(pending.count).toBe(1);

		// Remove the component, then change one's mind: the list draft comes back.
		const name = m.addon_notes_name();
		card('notes')
			.querySelector<HTMLButtonElement>(
				`button[aria-label="${m.addons_action_remove_named({ name })}"]`
			)!
			.click();
		await settle();
		document.querySelector<HTMLButtonElement>('[role="dialog"] button[type="submit"]')!.click();
		await settle();
		expect(pending.count).toBe(1);
		undo('notes');
		expect(pending.count).toBe(1);
		expect(card('notes').querySelectorAll('[data-entry]')).toHaveLength(1);
		await pending.save();
		await settle();
		expect(saveAddonAccess).toHaveBeenCalledWith('notes', {
			everyone: false,
			users: [],
			groups: [2]
		});
	});

	it('says that the component no longer exists on a 404 addon_not_found, not that it serves the server (W-6)', async () => {
		await chooseList('notes');
		saveAddonAccess.mockRejectedValueOnce(
			new ApiError(404, 'addon_not_found', 'No such component.')
		);
		await pending.save();
		await settle();
		const refusal = card('notes').querySelector('[data-refusal]')?.textContent;
		expect(refusal).toContain(m.addons_access_err_not_found());
		expect(refusal).not.toContain(m.addons_access_err_gone());
		saveAddonAccess.mockRejectedValueOnce(
			new ApiError(400, 'addon_for_server', 'Serves the server.')
		);
		await pending.save();
		await settle();
		expect(card('notes').querySelector('[data-refusal]')?.textContent).toContain(
			m.addons_access_err_gone()
		);
	});

	it('a component of the people whose rule could not be read says so, and reads again on request (D-1)', async () => {
		const unreadable = list();
		unreadable.addons[1] = addon('notes', { access: null });
		const adminAddons = api.adminAddons as unknown as ReturnType<typeof vi.spyOn>;
		adminAddons.mockResolvedValueOnce(unreadable);
		pending.discard();
		void unmount(instance!);
		document.body.innerHTML = '';
		instance = mount(Page, { target: document.body });
		await settle();

		expect(block('notes')?.hasAttribute('data-unreadable')).toBe(true);
		expect(card('notes').textContent).toContain(m.addons_access_unreadable());
		expect(radios('notes')).toHaveLength(0);
		expect(pending.count).toBe(0);

		const reads = adminAddons.mock.calls.length;
		const retry = [...card('notes').querySelectorAll<HTMLButtonElement>('button')].find(
			(b) => b.textContent?.trim() === m.action_retry()
		)!;
		retry.click();
		await settle();
		expect(adminAddons).toHaveBeenCalledTimes(reads + 1);
		expect(block('notes')?.hasAttribute('data-unreadable')).toBe(false);
		expect(radios('notes')).toHaveLength(2);
	});
});

function undo(id: string) {
	const name = m[`addon_${id}_name` as 'addon_notes_name']();
	card(id)
		.querySelector<HTMLButtonElement>(
			`button[aria-label="${m.addons_action_undo_named({ name })}"]`
		)!
		.click();
	flushSync();
}
