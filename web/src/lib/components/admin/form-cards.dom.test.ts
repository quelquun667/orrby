import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { SettingsChange } from '#lib/addons/model.ts';
import {
	buttonNamed,
	SAVED,
	settle,
	spyClient,
	type as typeInto
} from '#lib/directory/entra-testkit.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import DirectoryForm from './DirectorySettingsForm.svelte';
import EntraForm from './EntraSettingsForm.svelte';
import HistoryForm from './HistorySettingsForm.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
// A `resolve` that fills the parameters of the route, so that the link's address can be read.
vi.mock('$app/paths', () => ({
	resolve: (path: string, params?: { id?: string }) =>
		path.replace('/(app)', '').replace('[id]', params?.id ?? '')
}));
vi.mock('svelte-sonner', () => ({
	toast: Object.assign(vi.fn(), { error: vi.fn(), success: vi.fn() })
}));

/*
 * 1.13.0: the three settings forms draw sibling cards with their anchors
 * (#reglages, #test, #synchronisation), tell what a changed field held before
 * ("Modified: 60 before") and never tell anything of a secret but that it
 * changed.
 */
let instance: object | null = null;
let changes: (SettingsChange | null)[] = [];
const last = () => changes[changes.length - 1]!;
const onchange = (c: SettingsChange | null) => changes.push(c);
const noteOf = (key: string) =>
	document.querySelector<HTMLElement>(`[data-changed="${key}"]`)?.textContent?.trim();
const byId = (id: string) => document.getElementById(id)!;

beforeEach(() => {
	overwriteGetLocale(() => 'fr');
	changes = [];
});
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function openEntra(settings: object = SAVED, status = {}) {
	spyClient(settings as never, status);
	instance = mount(EntraForm, { target: document.body, props: { addonId: 'entra', onchange } });
	await settle();
}

const LDAP = {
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
const SSO = {
	issuer: 'https://login.orrby.test',
	clientId: 'orrby',
	scopes: ['openid', 'profile', 'email'],
	caCert: '',
	usernameClaim: 'preferred_username',
	groupsClaim: 'groups',
	accessGroup: 'orrby-users',
	allowedDomains: [],
	buttonLabel: '',
	linkedNoPassword: false
};

async function openDirectory(id: 'ldap' | 'sso') {
	vi.spyOn(api, 'addonSettings').mockResolvedValue({
		id,
		settings: { ...(id === 'ldap' ? LDAP : SSO) }
	});
	vi.spyOn(api.directory, 'ldapStatus').mockResolvedValue({
		passwordSet: true,
		lastSync: null,
		lastError: '',
		failures: 0,
		report: null,
		history: []
	});
	vi.spyOn(api.directory, 'ssoStatus').mockResolvedValue({
		configured: true,
		secretSet: true,
		ready: true,
		open: false,
		caExpired: false,
		lastError: null
	});
	vi.spyOn(api.directory, 'heldSync').mockResolvedValue(null);
	instance = mount(DirectoryForm, { target: document.body, props: { addonId: id, onchange } });
	await settle();
}

describe('the cards of the forms', () => {
	it('Entra ID: Settings, Test and Synchronization, each a titled section with its anchor', async () => {
		await openEntra();
		for (const anchor of ['reglages', 'test', 'synchronisation']) {
			const card = byId(anchor);
			expect(card.tagName).toBe('SECTION');
			const title = byId(card.getAttribute('aria-labelledby')!);
			expect(title.textContent?.trim()).not.toBe('');
		}
		// Sibling cards: none holds another, and the settings keep their data hook and title id.
		expect(byId('reglages').contains(byId('test'))).toBe(false);
		expect(byId('test').contains(byId('synchronisation'))).toBe(false);
		expect(byId('reglages').getAttribute('data-settings')).toBe('entra');
		expect(byId('reglages').getAttribute('aria-labelledby')).toBe(
			'directory-settings-title-entra'
		);
		expect(byId('test').querySelector('[data-test-result]')).not.toBeNull();
		expect(byId('synchronisation').querySelector('[data-sync]')).toBeNull();
		expect(byId('synchronisation').hasAttribute('data-sync')).toBe(true);
	});

	it('the directory: three cards; single sign-on: Settings and Test, no Synchronization', async () => {
		await openDirectory('ldap');
		expect(byId('reglages').getAttribute('data-settings')).toBe('ldap');
		expect(byId('reglages').getAttribute('aria-labelledby')).toBe(
			'directory-settings-title-ldap'
		);
		expect(byId('test')).not.toBeNull();
		expect(byId('synchronisation')).not.toBeNull();
		void unmount(instance!);
		document.body.innerHTML = '';
		await openDirectory('sso');
		expect(byId('reglages').getAttribute('aria-labelledby')).toBe(
			'directory-settings-title-sso'
		);
		expect(byId('test').tagName).toBe('SECTION');
		expect(document.getElementById('synchronisation')).toBeNull();
	});

	it('the version history: one Settings card', async () => {
		vi.spyOn(api, 'addonSettings').mockResolvedValue({ id: 'history', settings: {} });
		instance = mount(HistoryForm, {
			target: document.body,
			props: { addonId: 'history', onchange }
		});
		await settle();
		expect(byId('reglages').getAttribute('aria-labelledby')).toBe('history-settings-title');
		expect(byId('reglages').getAttribute('data-settings')).toBe('history');
		expect(document.getElementById('test')).toBeNull();
		expect(document.getElementById('synchronisation')).toBeNull();
	});

	it('Entra ID: the note on single sign-on is a link to its settings', async () => {
		await openEntra();
		const link = document.querySelector<HTMLAnchorElement>('[data-entra-note] a')!;
		expect(link.textContent?.trim()).toBe(m.addon_form_sso_link());
		expect(link.getAttribute('href')).toBe('/admin/components/sso');
	});
});

describe('the secret that expires, in the Entra ID form', () => {
	it('warns just above the secret field and borders the date and the secret in orange', async () => {
		await openEntra(SAVED, { secretExpiry: 'soon', secretExpiresOn: '2026-12-26' });
		const warning = document.querySelector('[data-secret-expiry="soon"]')!;
		expect(warning.textContent).toContain('26 décembre 2026');
		const secret = document.querySelector('[data-secret="client_secret"]')!;
		expect(
			warning.compareDocumentPosition(secret) & Node.DOCUMENT_POSITION_FOLLOWING
		).toBeTruthy();
		// "Just above": nothing but the warning sits between the date field and the secret.
		expect(warning.nextElementSibling).toBe(secret);
		expect(byId('entra-expiry').className).toContain('border-warning');
		void buttonNamed(m.addon_directory_secret_replace())!.click();
		flushSync();
		expect(byId('entra-secret').className).toContain('border-warning');
	});

	it('an expired secret says what to do; no warning when it does not expire', async () => {
		await openEntra(SAVED, { secretExpiry: 'expired', secretExpiresOn: '2026-12-20' });
		expect(document.querySelector('[data-secret-expiry="expired"]')!.textContent).toContain(
			m.addon_entra_banner_expired_todo()
		);
		void unmount(instance!);
		document.body.innerHTML = '';
		await openEntra();
		expect(document.querySelector('[data-secret-expiry]')).toBeNull();
		expect(byId('entra-expiry').className).not.toContain('border-warning');
	});
});

describe('"Modified: … before"', () => {
	it('Entra ID: a field changed is bordered and says what it held, and the change names it', async () => {
		await openEntra();
		typeInto('entra-intervalMinutes', '30');
		expect(noteOf('intervalMinutes')).toBe(m.addon_form_changed_before({ before: '60' }));
		expect(byId('entra-intervalMinutes').className).toContain('border-primary');
		expect(last().changed).toEqual([{ label: m.addon_entra_interval_label(), before: '60' }]);
		// Back to what is stored: no note, no change.
		typeInto('entra-intervalMinutes', '60');
		expect(noteOf('intervalMinutes')).toBeUndefined();
		expect(changes.at(-1)).toBeNull();
	});

	it('Entra ID: a value that was empty says so', async () => {
		await openEntra();
		typeInto('entra-expiry', '2027-01-31');
		expect(noteOf('secretExpiresOn')).toBe(
			m.addon_form_changed_before({ before: m.addon_form_before_empty() })
		);
		expect(last().changed).toEqual([
			{ label: m.addon_entra_expiry_label(), before: m.addon_form_before_empty() }
		]);
	});

	it('Entra ID: a secret is "Modified" alone, with no `before`, even with other fields changed', async () => {
		await openEntra();
		buttonNamed(m.addon_directory_secret_replace())!.click();
		flushSync();
		typeInto('entra-secret', 'a-secret-value-nobody-reads');
		typeInto('entra-intervalMinutes', '30');
		expect(noteOf('secret')).toBe(m.addon_form_changed_secret());
		const secret = last().changed!.find((f) => f.label === m.addon_entra_secret_label())!;
		expect(secret.before).toBeNull();
		expect(last().changed).toHaveLength(2);
		expect(JSON.stringify(last().changed)).not.toContain('a-secret-value-nobody-reads');
		expect(document.querySelector('[data-changed="secret"]')!.textContent).not.toContain(
			'a-secret-value-nobody-reads'
		);
	});

	it('the directory: a field says what it held; the password is "Modified" alone', async () => {
		await openDirectory('ldap');
		typeInto('directory-ldap-userBase', 'OU=Staff,DC=orrby,DC=test');
		expect(noteOf('userBase')).toBe(
			m.addon_form_changed_before({ before: 'OU=People,DC=orrby,DC=test' })
		);
		expect(byId('directory-ldap-userBase').className).toContain('border-primary');
		buttonNamed(m.addon_directory_secret_replace())!.click();
		flushSync();
		typeInto('directory-ldap-bindPassword', 'service-password-nobody-reads');
		expect(noteOf('bindPassword')).toBe(m.addon_form_changed_secret());
		const password = last().changed!.find(
			(f) => f.label === m.addon_ldap_bind_password_label()
		)!;
		expect(password.before).toBeNull();
		expect(JSON.stringify(last().changed)).not.toContain('service-password-nobody-reads');
		expect(
			last().changed!.find((f) => f.before === 'OU=People,DC=orrby,DC=test')
		).toBeDefined();
	});

	it('single sign-on: the client secret is "Modified" alone; a list reads as its lines', async () => {
		await openDirectory('sso');
		buttonNamed(m.addon_directory_secret_replace())!.click();
		flushSync();
		typeInto('directory-sso-clientSecret', 'sso-secret-nobody-reads');
		typeInto('directory-sso-accessGroup', 'orrby-staff');
		const secret = last().changed!.find((f) => f.label === m.addon_sso_client_secret_label())!;
		expect(secret.before).toBeNull();
		expect(noteOf('clientSecret')).toBe(m.addon_form_changed_secret());
		expect(noteOf('accessGroup')).toBe(m.addon_form_changed_before({ before: 'orrby-users' }));
		expect(JSON.stringify(last().changed)).not.toContain('sso-secret-nobody-reads');
	});

	it('the version history: the retention says what it held', async () => {
		vi.spyOn(api, 'addonSettings').mockResolvedValue({ id: 'history', settings: {} });
		instance = mount(HistoryForm, {
			target: document.body,
			props: { addonId: 'history', onchange }
		});
		await settle();
		typeInto('history-retention', '90');
		expect(noteOf('retentionDays')).toBe(m.addon_form_changed_before({ before: '30' }));
		expect(byId('history-retention').className).toContain('border-primary');
	});
});
