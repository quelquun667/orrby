import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import { createMockApi } from '#lib/api/mock.ts';
import type { Api, ApplyAddonsRequest, User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pending } from '#lib/forms/pending.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import Host from './ComponentPageHost.test-host.svelte';

/*
 * The settings of a component on its page (Administration > Components >
 * <name>) are pending changes of the page, like a removal or its list: the
 * page says "modified", nothing is sent before the page's "Save", leaving
 * asks, a refusal shows on the field and the change stays pending, and a
 * save sends the list and the removal before the settings. 1.13.0: moved
 * from the catalogue to the page of the component, the same assertions. The
 * form's own cases: history-settings-form.
 */
let instance: object | null = null;
let mock: Api;
let calls: string[];
let saveSettings: ReturnType<typeof vi.fn>;
let saveAccess: ReturnType<typeof vi.fn>;

function memoryStorage(): Pick<Storage, 'getItem' | 'setItem'> {
	let saved: string | null = null;
	return { getItem: () => saved, setItem: (_key, value) => (saved = value) };
}

/** The mock with History and Notes added; `calls` records the order of the writes. */
async function setup() {
	mock = createMockApi({ latencyMs: 0, preset: 'ready', storage: memoryStorage() });
	calls = [];
	saveSettings = vi.fn((id: string, body: Record<string, unknown>) => {
		calls.push('settings');
		return mock.saveAddonSettings(id, body);
	});
	vi.spyOn(api, 'adminAddons').mockImplementation(() => mock.adminAddons());
	vi.spyOn(api, 'addonImpact').mockImplementation((id) => mock.addonImpact(id));
	vi.spyOn(api, 'addonSettings').mockImplementation((id) => mock.addonSettings(id));
	vi.spyOn(api, 'saveAddonSettings').mockImplementation(saveSettings as never);
	saveAccess = vi.fn((id: string, request: Parameters<Api['saveAddonAccess']>[1]) => {
		calls.push('access');
		return mock.saveAddonAccess(id, request);
	});
	vi.spyOn(api, 'saveAddonAccess').mockImplementation(saveAccess as never);
	vi.spyOn(api, 'previewAddonAccess').mockImplementation((id, request) =>
		mock.previewAddonAccess(id, request)
	);
	vi.spyOn(api, 'applyAddons').mockImplementation((request: ApplyAddonsRequest) => {
		calls.push('apply');
		return mock.applyAddons(request);
	});
	vi.spyOn(api, 'me').mockImplementation(() => mock.me());
}

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function open(id = 'history') {
	instance = mount(Host, { target: document.body, props: { id } });
	await settle();
}

const card = (id: string) => document.querySelector<HTMLElement>(`[data-addon="${id}"]`)!;
const saveBar = () => document.querySelector<HTMLElement>('[data-slot="save-bar"]');
const dialog = () => document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]');
const retention = () => document.querySelector<HTMLInputElement>('#history-retention')!;
const failure = () => document.querySelector<HTMLElement>('[data-failure]');
const named = (id: string, label: string) =>
	card(id).querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`);
const historyName = () => m.addon_history_name();

async function click(button: HTMLElement | null | undefined) {
	expect(button).toBeTruthy();
	button!.click();
	await settle();
}

async function saveBarSave() {
	await click(
		[...saveBar()!.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === m.action_save()
		)
	);
}

function typeInto(input: HTMLInputElement, value: string) {
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

/** "Chosen groups and people" in the component's "Who can use it". */
async function chooseList(id: string) {
	card(id).querySelectorAll<HTMLInputElement>('input[type="radio"]')[1].click();
	await settle();
}

/** Types the retention and lets the page hear it. */
async function editRetention(value: string) {
	typeInto(retention(), value);
	await settle();
}

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	pending.settleWaiting(false);
	session.user = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

// The page loads the form by import() once the list is read; a cold import in the test runner
// can take longer than a wait, so it is loaded first (as leave-guard.dom.test.ts does).
beforeAll(async () => {
	await import('#lib/components/admin/HistorySettingsForm.svelte');
});

beforeEach(() => {
	session.addons = [];
	// Signed in: "Save and leave" goes on only for a session still open.
	session.user = { id: 1, username: 'alex' } as User;
});

describe('a setting changed on the page of a component', () => {
	it('marks the page modified and shows the save bar, and sends nothing yet', async () => {
		await setup();
		await open();
		expect(card('history').dataset.status).toBe('running');
		expect(saveBar()).toBeNull();
		await editRetention('45');
		expect(card('history').dataset.status).toBe('will_configure');
		expect(card('history').textContent).toContain(m.addons_state_will_configure());
		expect(saveBar()).not.toBeNull();
		expect(pending.count).toBe(1);
		expect(saveSettings).not.toHaveBeenCalled();
		// The form has no Save button of its own.
		expect(
			[...card('history').querySelectorAll('button')].map((b) => b.textContent?.trim())
		).not.toContain(m.action_save());
	});

	it('is no change any more once typed back to what is stored', async () => {
		await setup();
		await open();
		await editRetention('45');
		await editRetention('30');
		expect(card('history').dataset.status).toBe('running');
		expect(pending.count).toBe(0);
		expect(saveBar()).toBeNull();
	});

	it('is sent by the page Save, as the whole object, then the page is clean', async () => {
		await setup();
		await open();
		await editRetention('45');
		await saveBarSave();
		expect(saveSettings).toHaveBeenCalledTimes(1);
		expect(saveSettings).toHaveBeenCalledWith('history', {
			retentionDays: 45,
			unquotedMaxBytes: null
		});
		expect(card('history').dataset.status).toBe('running');
		expect(pending.count).toBe(0);
		expect(retention().value).toBe('45');
		// What the server stored is what a new read gives.
		expect((await mock.addonSettings('history')).settings.retentionDays).toBe(45);
	});

	it('counts the settings with the access list of the same component, in one Save', async () => {
		await setup();
		await open();
		await editRetention('45');
		await chooseList('history');
		expect(pending.count).toBe(2);
		await saveBarSave();
		expect(pending.count).toBe(0);
		// The list first, the settings after: the order of the writes.
		expect(calls).toEqual(['access', 'settings']);
	});
});

describe('leaving with a setting not saved', () => {
	it('opens the dialog with three buttons, and Stay keeps the change', async () => {
		await setup();
		await open();
		await editRetention('45');
		const leave = vi.fn();
		pending.askBeforeLeaving(leave);
		await settle();
		const labels = [...dialog()!.querySelectorAll('button')].map((b) => b.textContent?.trim());
		expect(labels).toEqual([m.leave_stay(), m.leave_discard(), m.leave_save()]);
		await click(dialog()!.querySelector('button'));
		expect(leave).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);
		expect(retention().value).toBe('45');
	});

	it('"Leave without saving" drops the change, the form shows what is stored again', async () => {
		await setup();
		await open();
		await editRetention('45');
		const leave = vi.fn();
		pending.askBeforeLeaving(leave);
		await settle();
		await click(dialog()!.querySelectorAll('button')[1]);
		expect(leave).toHaveBeenCalled();
		expect(saveSettings).not.toHaveBeenCalled();
		expect(pending.count).toBe(0);
		expect(retention().value).toBe('30');
		expect(card('history').dataset.status).toBe('running');
	});

	it('"Save and leave" sends the setting, then leaves', async () => {
		await setup();
		await open();
		await editRetention('45');
		const leave = vi.fn();
		pending.askBeforeLeaving(leave);
		await settle();
		await click(dialog()!.querySelectorAll('button')[2]);
		expect(saveSettings).toHaveBeenCalledWith('history', {
			retentionDays: 45,
			unquotedMaxBytes: null
		});
		expect(leave).toHaveBeenCalled();
	});

	it('stays when the save is refused: the dialog does not leave with a change lost', async () => {
		await setup();
		await open();
		await editRetention('45');
		saveSettings.mockRejectedValue(new ApiError(500, 'unknown', 'x'));
		const leave = vi.fn();
		pending.askBeforeLeaving(leave);
		await settle();
		await click(dialog()!.querySelectorAll('button')[2]);
		expect(leave).not.toHaveBeenCalled();
		expect(pending.count).toBe(1);
	});
});

describe('what the server refuses', () => {
	it('422 shows under the field it names, and the change stays pending', async () => {
		await setup();
		await open();
		await editRetention('45');
		saveSettings.mockRejectedValue(
			new ApiError(422, 'validation', 'invalid', {
				fields: { retentionDays: 'addon_history_settings_retention_range' }
			})
		);
		await saveBarSave();
		expect(document.querySelector('#history-retention-error')?.textContent).toContain(
			m.addon_history_settings_retention_range()
		);
		expect(failure()?.dataset.failure).toBe('settings');
		expect(card('history').dataset.status).toBe('will_configure');
		expect(pending.count).toBe(1);
		expect(retention().value).toBe('45');
		// Typing again clears it, and the next Save tries again.
		saveSettings.mockImplementation((id: string, body: Record<string, unknown>) =>
			mock.saveAddonSettings(id, body)
		);
		await editRetention('46');
		expect(document.querySelector('#history-retention-error')).toBeNull();
		await saveBarSave();
		expect(pending.count).toBe(0);
		expect(failure()).toBeNull();
	});

	it('409 (not added any more) says so on the page, and the change stays pending', async () => {
		await setup();
		await open();
		await editRetention('45');
		saveSettings.mockRejectedValue(new ApiError(409, 'addon_not_added', 'not added'));
		await saveBarSave();
		expect(card('history').textContent).toContain(m.addons_settings_gone());
		expect(card('history').dataset.status).toBe('will_configure');
		expect(pending.count).toBe(1);
	});

	it('another error says it could not be saved, and the change stays pending', async () => {
		await setup();
		await open();
		await editRetention('45');
		saveSettings.mockRejectedValue(new ApiError(500, 'unknown', 'x'));
		await saveBarSave();
		expect(card('history').textContent).toContain(m.addon_history_settings_save_error());
		expect(pending.count).toBe(1);
	});

	it('a draft not valid is refused before any call, on its field', async () => {
		await setup();
		await open();
		await editRetention('0');
		// Quiet while typing.
		expect(document.querySelector('#history-retention-error')).toBeNull();
		await saveBarSave();
		expect(saveSettings).not.toHaveBeenCalled();
		expect(calls).toEqual([]);
		expect(document.querySelector('#history-retention-error')?.textContent).toContain(
			m.addon_history_settings_retention_range()
		);
		expect(failure()?.dataset.failure).toBe('settings');
		expect(pending.count).toBe(1);
	});

	it('a refused list sends no setting: both stay pending', async () => {
		await setup();
		await open();
		await editRetention('45');
		await chooseList('history');
		saveAccess.mockRejectedValue(new ApiError(409, 'addon_busy', 'busy'));
		await saveBarSave();
		expect(saveSettings).not.toHaveBeenCalled();
		expect(pending.count).toBe(2);
	});
});

describe('settings and the adds and removals of the same save', () => {
	it('the page of a component to add has no form: its settings cannot be changed before it is added', async () => {
		await setup();
		await mock.applyAddons({
			changes: [
				{
					id: 'history',
					action: 'remove',
					data: 'keep'
				}
			]
		});
		await open();
		expect(card('history').dataset.status).toBe('removed');
		await click(named('history', m.addons_action_add_named({ name: historyName() })));
		expect(card('history').dataset.status).toBe('will_add');
		expect(document.querySelector('[data-settings="history"]')).toBeNull();
	});

	it('removing a component drops the settings it had changed', async () => {
		await setup();
		await open();
		await editRetention('45');
		await click(named('history', m.addons_action_remove_named({ name: historyName() })));
		await click(dialog()!.querySelector<HTMLButtonElement>('button[type="submit"]'));
		expect(card('history').dataset.status).toBe('will_remove');
		expect(document.querySelector('[data-settings="history"]')).toBeNull();
		expect(pending.count).toBe(1);
		await saveBarSave();
		expect(saveSettings).not.toHaveBeenCalled();
		expect(calls).toEqual(['apply']);
	});
});
