import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { beforeNavigate, goto } from '$app/navigation';
import { api, ApiError } from '#lib/api/index.ts';
import { createMockApi } from '#lib/api/mock.ts';
import type { Api, ApplyAddonsRequest, User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import Host from './ComponentPageHost.test-host.svelte';

/*
 * Saving from the page of a component, mounted with the leave guard over the
 * in-memory API: the list first, then the add, then the settings; each
 * refusal on its field or its section, the banner of a refused add taking
 * the focus; and leaving with a change asks with three buttons whatever the
 * way out (the breadcrumb, an Administration tab, the browser's back button,
 * the phone bar, a link to a component that needs this one), and stays when
 * "Save and leave" is refused.
 */
let instance: object | null = null;
let mock: Api;
let calls: string[];
let saveSettings: ReturnType<typeof vi.fn>;
let saveAccess: ReturnType<typeof vi.fn>;
let apply: ReturnType<typeof vi.fn>;

function memoryStorage(): Pick<Storage, 'getItem' | 'setItem'> {
	let saved: string | null = null;
	return { getItem: () => saved, setItem: (_key, value) => (saved = value) };
}

async function setup(extra: { demoEntra?: 'ready' } = {}) {
	mock = createMockApi({ latencyMs: 0, preset: 'ready', storage: memoryStorage(), ...extra });
	calls = [];
	saveSettings = vi.fn((id: string, body: Record<string, unknown>) => {
		calls.push('settings');
		return mock.saveAddonSettings(id, body);
	});
	saveAccess = vi.fn((id: string, request: Parameters<Api['saveAddonAccess']>[1]) => {
		calls.push('access');
		return mock.saveAddonAccess(id, request);
	});
	apply = vi.fn((request: ApplyAddonsRequest) => {
		calls.push('apply');
		return mock.applyAddons(request);
	});
	vi.spyOn(api, 'adminAddons').mockImplementation(() => mock.adminAddons());
	vi.spyOn(api, 'addonImpact').mockImplementation((id) => mock.addonImpact(id));
	vi.spyOn(api, 'addonSettings').mockImplementation((id) => mock.addonSettings(id));
	vi.spyOn(api, 'saveAddonSettings').mockImplementation(saveSettings as never);
	vi.spyOn(api, 'saveAddonAccess').mockImplementation(saveAccess as never);
	vi.spyOn(api, 'applyAddons').mockImplementation(apply as never);
	vi.spyOn(api, 'previewAddonAccess').mockImplementation((id, request) =>
		mock.previewAddonAccess(id, request)
	);
	vi.spyOn(api, 'me').mockImplementation(() => mock.me());
}

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function open(id: string) {
	instance = mount(Host, { target: document.body, props: { id } });
	await settle();
}

const root = () => document.querySelector<HTMLElement>('[data-addon-page]')!;
const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]');
const failure = () => document.querySelector<HTMLElement>('[data-failure]');
const press = (label: string) =>
	[...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(
		(b) => b.textContent?.trim() === label
	)!;

async function click(element: HTMLElement | null | undefined) {
	expect(element).toBeTruthy();
	element!.click();
	await settle();
}

async function chooseList() {
	await click(document.querySelectorAll<HTMLInputElement>('#acces input[type="radio"]')[1]);
}

async function editRetention(value: string) {
	const field = document.querySelector<HTMLInputElement>('#history-retention')!;
	field.value = value;
	field.dispatchEvent(new Event('input', { bubbles: true }));
	await settle();
}

/** A navigation, as SvelteKit's router reports it to the leave guard. */
function navigate(type: string, path: string | null, delta?: number) {
	const callback = vi.mocked(beforeNavigate).mock.calls.at(-1)?.[0];
	if (!callback) throw new Error('the guard did not register');
	const cancel = vi.fn();
	callback({
		type,
		from: { url: new URL(`http://localhost/admin/components/${root().dataset.addonPage}`) },
		to: path === null ? null : { url: new URL(`http://localhost${path}`) },
		delta,
		willUnload: false,
		cancel
	} as unknown as Parameters<typeof callback>[0]);
	return cancel;
}

beforeAll(async () => {
	await import('#lib/components/admin/HistorySettingsForm.svelte');
	await import('#lib/forms/LeaveDialog.svelte');
});

beforeEach(() => {
	session.addons = [];
	session.user = { id: 1, username: 'alex', isAdmin: true } as User;
	vi.mocked(beforeNavigate).mockClear();
	vi.mocked(goto).mockClear();
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	pending.discard();
	pending.settleWaiting(false);
	session.user = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('saving from the page of a component', () => {
	it('sends the list before the add, for this component only', async () => {
		await setup();
		await open('videopreviews');
		await click(root().querySelector<HTMLButtonElement>('button[data-addon-action]'));
		await chooseList();
		await pending.save();
		await settle();
		expect(calls).toEqual(['access', 'apply']);
		expect(saveAccess.mock.calls.map((c: unknown[]) => c[0])).toEqual(['videopreviews']);
		expect(apply).toHaveBeenCalledWith({ changes: [{ id: 'videopreviews', action: 'add' }] });
	});

	it('sends the list before the settings', async () => {
		await setup();
		await open('history');
		await editRetention('45');
		await chooseList();
		await pending.save();
		await settle();
		expect(calls).toEqual(['access', 'settings']);
		expect(pending.count).toBe(0);
	});

	it('a refused list shows in "Who can use it" and the banner, and nothing else is sent', async () => {
		await setup();
		await open('history');
		await editRetention('45');
		await chooseList();
		saveAccess.mockRejectedValueOnce(
			new ApiError(422, 'validation', 'invalid', { fields: { groups: 'unknown' } })
		);
		await pending.save();
		await settle();
		expect(document.querySelector('#acces [data-refusal]')?.textContent).toContain(
			m.addons_access_err_unknown()
		);
		expect(failure()?.dataset.failure).toBe('access');
		expect(saveAccess).toHaveBeenCalledTimes(1);
		expect(saveSettings).not.toHaveBeenCalled();
		expect(pending.count).toBe(2);
	});

	it('a refused add shows in the banner at the top, which takes the focus', async () => {
		await setup();
		await open('videopreviews');
		await click(root().querySelector<HTMLButtonElement>('button[data-addon-action]'));
		apply.mockRejectedValueOnce(new ApiError(409, 'addon_busy', 'busy'));
		await pending.save();
		await settle();
		const banner = failure()!;
		expect(banner.dataset.failure).toBe('busy');
		expect(banner.getAttribute('role')).toBe('alert');
		expect(document.activeElement).toBe(banner);
		expect(pending.count).toBe(1);
	});

	it('a refused setting shows under its field, and stays pending', async () => {
		await setup();
		await open('history');
		await editRetention('45');
		saveSettings.mockRejectedValueOnce(
			new ApiError(422, 'validation', 'invalid', {
				fields: { retentionDays: 'addon_history_settings_retention_range' }
			})
		);
		await pending.save();
		await settle();
		expect(document.querySelector('#history-retention-error')?.textContent).toContain(
			m.addon_history_settings_retention_range()
		);
		expect(pending.count).toBe(1);
	});

	it('a 409 addon_one_directory of the add is read as its own kind, on the page, and the add stays pending', async () => {
		await setup();
		await open('videopreviews');
		await click(root().querySelector<HTMLButtonElement>('button[data-addon-action]'));
		apply.mockRejectedValueOnce(new ApiError(409, 'addon_one_directory', 'no'));
		await pending.save();
		await settle();
		const banner = document.querySelector('[data-failure="one_directory"]');
		expect(banner?.textContent).toContain(m.addon_one_directory());
		expect(pending.count).toBe(1);
	});
});

describe('the save bar of the page of a component', () => {
	const status = () =>
		document
			.querySelector<HTMLElement>('[data-slot="save-bar"] [role="status"]')!
			.textContent!.trim();

	it('counts the settings it names, and the list as one more name', async () => {
		await setup();
		await open('history');
		await editRetention('45');
		expect(pending.count).toBe(1);
		await chooseList();
		expect(pending.count).toBe(2);
		expect(pending.detail).toContain(m.addon_page_section_access());
		// As many names as the number says.
		expect(pending.detail.split(', ')).toHaveLength(2);
		expect(status()).toContain(pending.detail);
	});

	it('without a name to give (an add and its list), says the number only', async () => {
		await setup();
		await open('videopreviews');
		await click(root().querySelector<HTMLButtonElement>('button[data-addon-action]'));
		await chooseList();
		expect(pending.count).toBe(2);
		expect(document.querySelector('[data-save-bar-detail]')).toBeNull();
		expect(status()).toContain(m.pending_count({ count: 2 }));
	});
});

describe('a save running locks the page of a component', () => {
	/** A call of the mock that stays open until the test lets it go. */
	function hold<T>(spy: ReturnType<typeof vi.fn>, answer: () => Promise<T>): () => void {
		let release: () => void = () => {};
		spy.mockImplementationOnce(
			() =>
				new Promise((resolve) => {
					release = () => resolve(answer());
				})
		);
		return () => release();
	}

	it('"Add" and "Undo" cannot be pressed: an Undo would hide an add already sent', async () => {
		await setup();
		await open('videopreviews');
		const button = () => root().querySelector<HTMLButtonElement>('button[data-addon-action]')!;
		await click(button());
		expect(button().disabled).toBe(false);
		const release = hold(apply, () =>
			mock.applyAddons({ changes: [{ id: 'videopreviews', action: 'add' }] })
		);
		const saving = pending.save();
		await settle();
		expect(button().disabled).toBe(true);
		release();
		await saving;
		await settle();
	});

	it('the settings form cannot be edited', async () => {
		await setup();
		await open('history');
		await editRetention('45');
		const field = () => document.querySelector<HTMLInputElement>('#history-retention')!;
		expect(field().matches(':disabled')).toBe(false);
		const release = hold(saveSettings, () =>
			mock.saveAddonSettings('history', { retentionDays: 45 })
		);
		const saving = pending.save();
		await settle();
		expect(field().matches(':disabled')).toBe(true);
		release();
		await saving;
		await settle();
		expect(field().matches(':disabled')).toBe(false);
	});

	it('the list of who can use it cannot be changed', async () => {
		await setup();
		await open('notes');
		await chooseList();
		const radios = () => [
			...document.querySelectorAll<HTMLInputElement>('#acces input[type="radio"]')
		];
		expect(radios().every((r) => !r.matches(':disabled'))).toBe(true);
		const release = hold(saveAccess, () =>
			mock.saveAddonAccess('notes', { everyone: false, users: [], groups: [] } as never)
		);
		const saving = pending.save();
		await settle();
		expect(radios().length).toBeGreaterThan(0);
		expect(radios().every((r) => r.matches(':disabled'))).toBe(true);
		release();
		await saving;
		await settle();
	});
});

describe('"Add" greyed by the other directory, on the page of a component', () => {
	it('AD/LDAP with Entra ID added: the button is disabled and says why', async () => {
		await setup({ demoEntra: 'ready' });
		await open('ldap');
		const button = root().querySelector<HTMLButtonElement>('button[data-addon-action]')!;
		expect(button.disabled).toBe(true);
		expect(button.getAttribute('aria-describedby')).toBe('addon-page-blocked');
		expect(document.getElementById('addon-page-blocked')?.textContent).toContain(
			m.addons_catalog_not_with_entra()
		);
	});
});

describe('leaving the page of a component with a change', () => {
	async function withChange() {
		await setup();
		await open('history');
		await editRetention('45');
		expect(pending.count).toBe(1);
	}

	async function expectAsked(cancel: ReturnType<typeof vi.fn>) {
		await settle();
		expect(cancel).toHaveBeenCalled();
		await vi.waitFor(() => expect(dialog()).not.toBeNull());
		const labels = [...dialog()!.querySelectorAll('button')].map((b) => b.textContent?.trim());
		expect(labels).toEqual([m.leave_stay(), m.leave_discard(), m.leave_save()]);
	}

	it('asks by the breadcrumb', async () => {
		await withChange();
		const crumb = document.querySelector<HTMLAnchorElement>('[data-breadcrumb] a')!;
		expect(crumb.getAttribute('href')).toBe('/(app)/admin/components');
		await expectAsked(navigate('link', '/admin/components'));
	});

	it('asks by a tab of the Administration', async () => {
		await withChange();
		await expectAsked(navigate('link', '/admin/users'));
	});

	it("asks by the browser's back button", async () => {
		await withChange();
		await expectAsked(navigate('popstate', '/admin/components', -1));
	});

	it('asks by the phone bar, which leads to the catalogue', async () => {
		await withChange();
		await expectAsked(navigate('link', '/admin/components'));
	});

	it('asks by a link to a component that needs this one', async () => {
		await setup();
		// The mock has no Calendar: Notes stands for a component that CalDAV needs.
		const read = mock.adminAddons.bind(mock);
		vi.spyOn(api, 'adminAddons').mockImplementation(async () => {
			const list = await read();
			return {
				...list,
				addons: list.addons.map((a) =>
					a.id === 'notes' ? { ...a, requiredBy: ['caldav'] } : a
				)
			};
		});
		await open('notes');
		await chooseList();
		expect(pending.count).toBe(1);
		expect(document.querySelector('[data-required-link="caldav"]')).not.toBeNull();
		await expectAsked(navigate('link', '/admin/components/caldav'));
	});

	it('stays when "Save and leave" is refused', async () => {
		await withChange();
		await expectAsked(navigate('link', '/admin/components'));
		saveSettings.mockRejectedValue(new ApiError(500, 'unknown', 'x'));
		await click(press(m.leave_save()));
		expect(goto).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);
		expect(root().dataset.addonPage).toBe('history');
	});
});
