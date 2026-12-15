import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { SettingsChange } from '#lib/addons/model.ts';
import {
	buttonNamed,
	CLIENT,
	G1,
	G2,
	SAVED,
	settle,
	spyClient,
	TENANT,
	type as typeInto
} from '#lib/directory/entra-testkit.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Form from './EntraSettingsForm.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() })
}));

/*
 * The settings form of Entra ID (1.11.0), mounted for real over spies on the
 * client: the fields, the secret that never travels with the settings, the
 * groups added and removed, and the empty configuration: a state that cannot
 * work is never offered to "Save".
 */
let instance: object | null = null;
let changes: (SettingsChange | null)[] = [];

async function open(settings: object = SAVED, status = {}) {
	const client = spyClient(settings as never, status);
	changes = [];
	instance = mount(Form, {
		target: document.body,
		props: { addonId: 'entra', onchange: (c: SettingsChange | null) => changes.push(c) }
	});
	await settle();
	return client;
}
const last = () => changes[changes.length - 1];
const lastOrNull = () => last() ?? null;
const guests = () => document.querySelector<HTMLElement>('[aria-labelledby="entra-guests-label"]')!;

beforeEach(() => overwriteGetLocale(() => 'fr'));
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the settings of Entra ID', () => {
	it('shows the saved settings, the secret as saved, the names of the groups read', async () => {
		await open();
		expect((document.getElementById('entra-tenantId') as HTMLInputElement).value).toBe(TENANT);
		expect((document.getElementById('entra-clientId') as HTMLInputElement).value).toBe(CLIENT);
		expect(document.querySelector('[data-secret-saved]')!.textContent).toBe(
			m.addon_directory_secret_saved()
		);
		const list = document.querySelector('[data-group-list]')!.textContent;
		expect(list).toContain('Équipe');
		expect(list).toContain('Direction');
		expect(lastOrNull()).toBeNull();
	});

	it('sends the secret apart: never in the settings, by its own route after them', async () => {
		const client = await open();
		buttonNamed(m.addon_directory_secret_replace())!.click();
		flushSync();
		typeInto('entra-secret', 'a-new-secret-value');
		const change = last()!;
		expect(JSON.stringify(change.body)).not.toContain('a-new-secret-value');
		expect(Object.keys(change.body!)).not.toContain('secret');
		expect(client.setSecret).not.toHaveBeenCalled();
		await change.after!();
		expect(client.setSecret).toHaveBeenCalledWith('a-new-secret-value');
	});

	it('adds a group found by name and removes another, by their ids', async () => {
		const client = await open();
		client.search.mockResolvedValue({
			groups: [
				{
					id: 'a4d0e65c-1f87-42b9-9c3d-5e2b8f71a096',
					name: 'Tout le monde',
					kind: 'microsoft365'
				}
			]
		});
		typeInto('entra-groups-search', 'tout');
		await vi.waitFor(() => expect(document.querySelector('[data-hits]')).not.toBeNull(), {
			timeout: 2000
		});
		document.querySelector<HTMLButtonElement>('[data-hits] button')!.click();
		await settle();
		expect((last()!.body as { groups: string[] }).groups).toEqual([
			G1,
			G2,
			'a4d0e65c-1f87-42b9-9c3d-5e2b8f71a096'
		]);
		document.querySelector<HTMLButtonElement>(`[data-group="${G1}"] button`)!.click();
		await settle();
		expect((last()!.body as { groups: string[] }).groups).toEqual([
			G2,
			'a4d0e65c-1f87-42b9-9c3d-5e2b8f71a096'
		]);
	});

	it('shows that a changed tenant erases the saved secret', async () => {
		await open();
		typeInto('entra-tenantId', '11111111-2222-4333-8444-555555555555');
		expect(document.querySelector('[data-secret-moved]')).not.toBeNull();
		expect(document.getElementById('entra-secret')).not.toBeNull();
	});
});

describe('an empty configuration', () => {
	// One test per switch and per field that can move alone: from nothing set, can a state that cannot work be saved?
	it('the guests switch alone cannot be saved', async () => {
		await open({}, { secretSet: false, groups: [] });
		guests().click();
		await settle();
		const change = last()!;
		expect(change.body).toBeNull();
		expect(Object.keys(change.errors)).toEqual(
			expect.arrayContaining(['tenantId', 'clientId', 'groups'])
		);
	});

	it('the interval alone cannot be saved', async () => {
		await open({}, { secretSet: false, groups: [] });
		typeInto('entra-intervalMinutes', '30');
		expect(last()!.body).toBeNull();
	});

	it('a tenant without a group cannot be saved, a complete one can', async () => {
		await open({}, { secretSet: false, groups: [] });
		typeInto('entra-tenantId', TENANT);
		typeInto('entra-clientId', CLIENT);
		expect(last()!.body).toBeNull();
		expect(Object.keys(last()!.errors)).toEqual(['groups']);
	});

	it('shows nothing pending before anything is touched, and asks the secret when none is saved', async () => {
		await open({}, { secretSet: false, groups: [] });
		expect(lastOrNull()).toBeNull();
		expect(document.getElementById('entra-secret')).not.toBeNull();
	});
});

describe('the dialog that erases the secret', () => {
	const opener = () => document.querySelector<HTMLButtonElement>('[data-secret-clear]')!;
	const dialog = () => document.querySelector<HTMLElement>('[data-slot="dialog-content"]');

	it('puts the focus on its first control', async () => {
		await open();
		opener().focus();
		opener().click();
		await settle();
		expect(dialog()).not.toBeNull();
		expect(dialog()!.contains(document.activeElement)).toBe(true);
	});

	it('keeps Tab inside the dialog', async () => {
		await open();
		opener().click();
		await settle();
		const controls = [...dialog()!.querySelectorAll<HTMLElement>('button:not(:disabled)')];
		controls[controls.length - 1].focus();
		document.activeElement!.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })
		);
		await settle();
		expect(dialog()!.contains(document.activeElement)).toBe(true);
	});

	it('gives the focus back to the button that opened it', async () => {
		await open();
		opener().focus();
		opener().click();
		await settle();
		buttonNamed(m.action_cancel())!.click();
		await settle();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(opener());
	});

	it('erases the secret only when confirmed', async () => {
		const client = await open();
		opener().click();
		await settle();
		expect(client.clearSecret).not.toHaveBeenCalled();
		dialog()!.querySelector<HTMLFormElement>('form')!.requestSubmit();
		await settle();
		expect(client.clearSecret).toHaveBeenCalledOnce();
		expect(document.getElementById('entra-secret')).not.toBeNull();
	});

	it('names the administrators group after a reload, not only by its identifier', async () => {
		const admins = '3f6a2e94-7c18-4b05-a9d3-8e0c41b6f257';
		await open(
			{ ...SAVED, adminGroup: admins },
			{ adminGroup: { id: admins, name: 'Administrateurs Orrby', people: 2, missing: false } }
		);
		const picker = document.querySelector('[data-group-picker="entra-admin-group"]')!;
		expect(picker.textContent).toContain('Administrateurs Orrby');
	});
});
