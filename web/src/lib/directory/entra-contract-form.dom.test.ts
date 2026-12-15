import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { SettingsChange } from '#lib/addons/model.ts';
import Form from '#lib/components/admin/EntraSettingsForm.svelte';
import { bodyOf, draftOf } from './entra.ts';
import { CLIENT, G1, settle, spyClient, TENANT, type as typeInto } from './entra-testkit.ts';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));
vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() })
}));

/*
 * The real form against the server's keys: what it reports to the page when
 * it is complete has exactly the keys of internal/addons/entra/testdata/
 * settings-keys.json, which does not exist yet where this was written; the
 * list is copied from the contract (see entra-contract.test.ts).
 */
const SERVER_KEYS = [
	'adminGroup',
	'clientId',
	'cloud',
	'groups',
	'includeGuests',
	'intervalMinutes',
	'secretExpiresOn',
	'tenantId'
];

let instance: object | null = null;
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the Entra ID form against the keys of the server', () => {
	it('an incomplete form sends no body, only what is missing', async () => {
		spyClient({}, { secretSet: false, groups: [] });
		let change: SettingsChange | null = null;
		instance = mount(Form, {
			target: document.body,
			props: { addonId: 'entra', onchange: (c: SettingsChange | null) => (change = c) }
		});
		await settle();
		typeInto('entra-tenantId', TENANT);
		typeInto('entra-clientId', CLIENT);
		flushSync();
		const sent = change as SettingsChange | null;
		expect(sent!.body).toBeNull();
		expect(Object.keys(sent!.errors)).toEqual(['groups']);
	});

	it('a complete form sends exactly the keys of the server', async () => {
		spyClient({ tenantId: TENANT, clientId: CLIENT, groups: [G1] }, { groups: [] });
		let change: SettingsChange | null = null;
		instance = mount(Form, {
			target: document.body,
			props: { addonId: 'entra', onchange: (c: SettingsChange | null) => (change = c) }
		});
		await settle();
		typeInto('entra-intervalMinutes', '30');
		flushSync();
		const sent = change as SettingsChange | null;
		expect(sent!.errors).toEqual({});
		expect(Object.keys(sent!.body!).sort()).toEqual(SERVER_KEYS);
		expect(Object.keys(bodyOf(draftOf({}))).sort()).toEqual(SERVER_KEYS);
	});
});
