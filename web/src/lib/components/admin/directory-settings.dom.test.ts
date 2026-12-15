import { flushSync, mount, unmount } from 'svelte';
import { toast } from 'svelte-sonner';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { SettingsChange } from '#lib/addons/model.ts';
import type {
	DirectoryHeldSync,
	LdapStatus,
	LdapTestReport,
	SsoTestReport
} from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Form from './DirectorySettingsForm.svelte';
import Panel from './DirectorySyncPanel.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/paths', () => ({ resolve: (path: string) => path }));

/*
 * The settings form of the directory (ldap) and its synchronization panel
 * (#306), mounted for real over spies on the client: the form never reads
 * a password back, sends it by its own route after the settings, tests the
 * draft; the panel shows the sync the core holds and applies it by its date.
 */
let instance: object | null = null;

async function settle() {
	for (let i = 0; i < 8; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

const stored = {
	kind: 'ad',
	servers: ['ldaps://dc1.orrby.test'],
	caCert: '',
	bindDn: 'CN=orrby-read,DC=orrby,DC=test',
	userBase: 'OU=People,DC=orrby,DC=test',
	userFilter: '',
	usernameAttr: 'sAMAccountName',
	displayNameAttr: 'displayName',
	emailAttr: 'mail',
	idAttr: 'objectGUID',
	disabledAttr: '',
	groups: [],
	adminGroup: '',
	intervalMinutes: 60
};
const status = (fields: Partial<LdapStatus> = {}): LdapStatus => ({
	passwordSet: true,
	lastSync: '2026-11-26T08:00:00Z',
	lastError: '',
	failures: 0,
	report: null,
	history: [],
	...fields
});

const changes: (SettingsChange | null)[] = [];
const last = () => changes[changes.length - 1];

async function openForm(passwordSet = true) {
	changes.length = 0;
	vi.spyOn(api, 'addonSettings').mockResolvedValue({ id: 'ldap', settings: { ...stored } });
	vi.spyOn(api.directory, 'ldapStatus').mockResolvedValue(status({ passwordSet }));
	instance = mount(Form, {
		target: document.body,
		props: { addonId: 'ldap', onchange: (c: SettingsChange | null) => changes.push(c) }
	});
	await settle();
}

function typeInto(input: HTMLInputElement | HTMLTextAreaElement, value: string) {
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}
const field = (key: string) =>
	document.querySelector<HTMLInputElement & HTMLTextAreaElement>(`#directory-ldap-${key}`)!;
const button = (text: string) =>
	[...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === text)!;

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	overwriteGetLocale(() => 'en');
});

describe('the directory settings form', () => {
	it('shows a saved password as saved, never as a value, and reports no change', async () => {
		overwriteGetLocale(() => 'fr');
		await openForm();
		expect(document.querySelector('[data-secret-saved]')?.textContent).toBe(
			m.addon_directory_secret_saved()
		);
		expect(document.querySelector('#directory-ldap-bindPassword')).toBeNull();
		expect(changes.every((c) => c === null)).toBe(true);
	});

	it('sends the settings without the password, and the password after them by its own route', async () => {
		await openForm();
		const set = vi.spyOn(api.directory, 'setLdapPassword').mockResolvedValue();
		button(m.addon_directory_secret_replace()).click();
		flushSync();
		typeInto(field('bindPassword'), 'new-secret');
		await settle();
		const change = last()!;
		expect(change.body).not.toBeNull();
		expect(JSON.stringify(change.body)).not.toContain('new-secret');
		expect(set).not.toHaveBeenCalled();
		await change.after!();
		expect(set).toHaveBeenCalledWith('new-secret');
	});

	it('asks the password again when the servers change, and says why', async () => {
		await openForm();
		typeInto(field('servers'), 'ldaps://elsewhere.test');
		await settle();
		expect(document.body.textContent).toContain(m.addon_directory_secret_moved());
		expect(last()!.body).toBeNull();
		expect(last()!.errors).toHaveProperty('bindPassword');
	});

	it('turns a refused password into a validation error under its field', async () => {
		await openForm();
		vi.spyOn(api.directory, 'setLdapPassword').mockRejectedValue(
			new ApiError(422, 'addon_ldap_password_invalid', 'no')
		);
		button(m.addon_directory_secret_replace()).click();
		flushSync();
		typeInto(field('bindPassword'), 'x');
		await settle();
		await expect(last()!.after!()).rejects.toMatchObject({
			status: 422,
			code: 'validation',
			fields: { bindPassword: 'addon_ldap_password_invalid' }
		});
	});

	it('tests the draft with the typed password, and says what stopped it', async () => {
		await openForm(false);
		const report: LdapTestReport = {
			ok: false,
			step: 'tls',
			key: 'addon_ldap_tls',
			certificate: {
				subject: 'CN=dc1',
				issuer: 'CN=ORRBY-CA',
				names: ['dc1.orrby.test'],
				notAfter: '2027-12-01T00:00:00Z'
			},
			usersFound: 0,
			lockoutThreshold: 0,
			lockoutWarning: false,
			caExpired: false
		};
		const save = vi.spyOn(api, 'saveAddonSettings');
		const test = vi.spyOn(api.directory, 'testLdap').mockResolvedValue(report);
		typeInto(field('bindPassword'), 'typed');
		button(m.addon_directory_test()).click();
		await settle();
		expect(test).toHaveBeenCalledOnce();
		expect(test.mock.calls[0][1]).toBe('typed');
		expect(JSON.stringify(test.mock.calls[0][0])).not.toContain('typed');
		const shown = document.querySelector('[data-test-result]')!.textContent!;
		expect(shown).toContain(m.addon_directory_test_failed());
		expect(shown).toContain('CN=ORRBY-CA');
		// Nothing was saved by a test.
		expect(save).not.toHaveBeenCalled();
	});

	it('shows the disabled-account attribute only for another LDAP server', async () => {
		await openForm();
		expect(field('disabledAttr')).toBeNull();
		const kind = document.querySelector<HTMLSelectElement>('#directory-ldap-kind')!;
		kind.value = 'ldap';
		kind.dispatchEvent(new Event('change', { bubbles: true }));
		await settle();
		expect(field('disabledAttr')).not.toBeNull();
	});
});

const held = (heldAt: string): DirectoryHeldSync => ({
	heldAt,
	report: {
		held: true,
		heldFor: ['disable'],
		wouldDisable: 37,
		rejected: 0,
		adminsGranted: 0,
		adminsRevoked: 0,
		membersRemoved: 4,
		created: 0,
		updated: 0,
		disabled: 0,
		reenabled: 0,
		missing: 0,
		conflicts: 0,
		groupsCreated: 0,
		groupsUpdated: 0
	}
});

async function openPanel(current: DirectoryHeldSync | null, failures = 0) {
	vi.spyOn(api.directory, 'ldapStatus').mockResolvedValue(status({ failures }));
	const read = vi.spyOn(api.directory, 'heldSync').mockResolvedValue(current);
	instance = mount(Panel, { target: document.body });
	await settle();
	return read;
}

describe('the single sign-on form, Test and the groups scope', () => {
	const ssoStored = {
		issuer: 'https://dex.orrby.test',
		clientId: 'orrby',
		scopes: [],
		caCert: '',
		usernameClaim: '',
		groupsClaim: '',
		accessGroup: 'orrby-users',
		allowedDomains: [],
		label: ''
	};
	const report = (fields: Partial<SsoTestReport> = {}): SsoTestReport => ({
		ok: true,
		problems: [],
		warnings: [],
		certificate: null,
		endpoints: null,
		...fields
	});
	async function openSso(settings: Record<string, unknown> = ssoStored) {
		vi.spyOn(api, 'addonSettings').mockResolvedValue({ id: 'sso', settings });
		vi.spyOn(api.directory, 'ssoStatus').mockResolvedValue({
			configured: true,
			secretSet: true,
			ready: true,
			open: false,
			caExpired: false,
			lastError: null
		});
		instance = mount(Form, {
			target: document.body,
			props: { addonId: 'sso', onchange: () => {} }
		});
		await settle();
	}
	const result = () => document.querySelector('[data-test-result]')!;

	it('keeps Test ok and says under it that the groups scope is not asked', async () => {
		await openSso();
		// The scopes field is part of the form.
		expect(document.querySelector('#directory-sso-scopes')).not.toBeNull();
		vi.spyOn(api.directory, 'testSso').mockResolvedValue(
			report({ warnings: ['addon_sso_test_warn_groups_scope'] })
		);
		button(m.addon_directory_test()).click();
		await settle();
		expect(result().textContent).toContain(m.addon_directory_test_ok());
		const warnings = result().querySelector('[data-sso-warnings]')!;
		expect(warnings.textContent).toContain('groups scope is not requested');
		expect(warnings.textContent).toContain('Entra ID sends the groups');
	});

	it('tests with the typed secret, outside the settings, and saves nothing', async () => {
		await openSso();
		const save = vi.spyOn(api, 'saveAddonSettings');
		const setSecret = vi.spyOn(api.directory, 'setSsoSecret');
		const test = vi.spyOn(api.directory, 'testSso').mockResolvedValue(report());
		button(m.addon_directory_secret_replace()).click();
		await settle();
		typeInto(
			document.querySelector<HTMLInputElement>('#directory-sso-clientSecret')!,
			'typed-secret'
		);
		button(m.addon_directory_test()).click();
		await settle();
		expect(test).toHaveBeenCalledOnce();
		expect(test.mock.calls[0][1]).toBe('typed-secret');
		expect(JSON.stringify(test.mock.calls[0][0])).not.toContain('typed-secret');
		expect(result().textContent).toContain(m.addon_directory_test_ok());
		expect(save).not.toHaveBeenCalled();
		expect(setSecret).not.toHaveBeenCalled();
	});

	it('tests without a secret when none is typed', async () => {
		await openSso();
		const test = vi.spyOn(api.directory, 'testSso').mockResolvedValue(report());
		button(m.addon_directory_test()).click();
		await settle();
		expect(test).toHaveBeenCalledOnce();
		expect(test.mock.calls[0][1]).toBeUndefined();
	});

	it('shows no warning when the server sends none', async () => {
		await openSso();
		vi.spyOn(api.directory, 'testSso').mockResolvedValue(report());
		button(m.addon_directory_test()).click();
		await settle();
		expect(result().textContent).toContain(m.addon_directory_test_ok());
		expect(result().querySelector('[data-sso-warnings]')).toBeNull();
	});
});

describe('the synchronization panel and the held sync', () => {
	it('shows the sync the core holds and applies it by its date after a confirmation', async () => {
		await openPanel(held('2026-11-26T06:00:00Z'));
		expect(document.querySelector('[data-held]')!.textContent).toContain(
			m.addon_ldap_held_title({ count: 37 })
		);
		const apply = vi.spyOn(api.directory, 'applyHeld').mockResolvedValue(held('x').report);
		button(m.addon_ldap_held_apply()).click();
		await settle();
		// The confirmation window comes first: nothing is sent yet.
		expect(apply).not.toHaveBeenCalled();
		const confirm = [...document.querySelectorAll('[role="dialog"] button[type="submit"]')][0];
		(confirm as HTMLButtonElement).click();
		await settle();
		expect(apply).toHaveBeenCalledWith('2026-11-26T06:00:00Z');
	});

	it('reads the list again when a newer sync replaced the one seen (409 conflict_stale)', async () => {
		const read = await openPanel(held('2026-11-26T06:00:00Z'));
		vi.spyOn(api.directory, 'applyHeld').mockRejectedValue(
			new ApiError(409, 'conflict_stale', 'newer')
		);
		const error = vi.spyOn(toast, 'error').mockReturnValue(1);
		button(m.addon_ldap_held_apply()).click();
		await settle();
		const submit = document.querySelector<HTMLButtonElement>(
			'[role="dialog"] button[type="submit"]'
		)!;
		submit.click();
		await settle();
		expect(error).toHaveBeenCalledWith(m.addon_ldap_held_stale());
		expect(read.mock.calls.length).toBeGreaterThan(1);
	});

	it('shows nothing held when the core holds nothing, and the banner from three failures', async () => {
		await openPanel(null, 3);
		expect(document.querySelector('[data-held]')).toBeNull();
		expect(document.querySelector('[data-failures]')).not.toBeNull();
	});
});

describe('the single sign-on form without an access group nor domains', () => {
	// Stored with a group; the admin empties it: refused alone, taken with
	// Entra ID added or being added (owner's decision, 2026-12-15).
	async function openSso(directoryGate: boolean) {
		changes.length = 0;
		vi.spyOn(api, 'addonSettings').mockResolvedValue({
			id: 'sso',
			settings: {
				issuer: 'https://login.microsoftonline.test/t/v2.0',
				clientId: 'orrby',
				scopes: [],
				caCert: '',
				usernameClaim: '',
				groupsClaim: '',
				accessGroup: 'orrby-users',
				allowedDomains: [],
				label: ''
			}
		});
		vi.spyOn(api.directory, 'ssoStatus').mockResolvedValue({
			configured: true,
			secretSet: true,
			ready: true,
			open: true,
			caExpired: false,
			lastError: null
		});
		instance = mount(Form, {
			target: document.body,
			props: {
				addonId: 'sso',
				directoryGate,
				onchange: (c: SettingsChange | null) => changes.push(c)
			}
		});
		await settle();
		typeInto(document.querySelector<HTMLInputElement>('#directory-sso-accessGroup')!, '');
		await settle();
	}
	const info = () => document.querySelector('[data-entra-gate]');

	it('alone: refused, as the server', async () => {
		await openSso(false);
		const last = changes.at(-1)!;
		expect(last.body).toBeNull();
		expect(last.errors).toMatchObject({ accessGroup: 'addon_sso_settings_open' });
		expect(info()).toBeNull();
	});

	it('with Entra ID: sent, and a line says who signs in', async () => {
		await openSso(true);
		const last = changes.at(-1)!;
		expect(last.body).not.toBeNull();
		expect(last.errors).toEqual({});
		expect(info()!.textContent).toContain(m.addon_sso_settings_entra_gate());
	});
});
