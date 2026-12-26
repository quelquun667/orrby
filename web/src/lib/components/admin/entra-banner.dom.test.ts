import { mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { settle, status } from '#lib/directory/entra-testkit.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import Banner from './EntraSecretBanner.svelte';

const nav = vi.hoisted(() => ({ page: { url: new URL('http://localhost/admin/users') } }));
vi.mock('$app/state', () => ({ page: nav.page }));
vi.mock('$app/paths', () => ({
	resolve: (path: string, params?: { id?: string }) => path.replace('[id]', params?.id ?? '')
}));

/* The banner of the client secret that expires: soon, expired, the sentence about single sign-on, administrators only. */
let instance: object | null = null;

async function open(fields: Parameters<typeof status>[0], admin = true) {
	session.user = { id: 1, username: 'alex', isAdmin: admin } as User;
	const read = vi.spyOn(api.directory, 'entraStatus').mockResolvedValue(status(fields));
	instance = mount(Banner, { target: document.body });
	await settle();
	return read;
}
const banner = () => document.querySelector<HTMLElement>('[data-entra-banner]');

beforeEach(() => {
	overwriteGetLocale(() => 'fr');
	nav.page.url = new URL('http://localhost/admin/users');
});
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	session.user = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the Entra ID secret banner', () => {
	it('soon: says the date and asks for a new secret', async () => {
		await open({ secretExpiry: 'soon', secretExpiresOn: '2027-03-01' });
		expect(banner()!.dataset.entraBanner).toBe('soon');
		// Not on the Components page: the sentence does not say "here".
		expect(banner()!.textContent).toContain(
			m.addon_entra_banner_soon_elsewhere({ date: '1 mars 2027' })
		);
	});

	it('expired: says syncs are stopped and nobody is disabled', async () => {
		await open({ secretExpiry: 'expired', secretExpiresOn: '2026-12-01' });
		expect(banner()!.dataset.entraBanner).toBe('expired');
		expect(banner()!.textContent).toContain(
			m.addon_entra_banner_expired({ date: '1 décembre 2026' })
		);
		expect(banner()!.getAttribute('role')).toBe('alert');
	});

	it('adds the sentence about the single sign-on application', async () => {
		await open({ secretExpiry: 'soon', secretExpiresOn: '2027-03-01' });
		expect(banner()!.querySelector('[data-entra-banner-sso]')!.textContent).toBe(
			m.addon_entra_banner_sso()
		);
	});

	it('shows nothing when the secret is fine', async () => {
		await open({ secretExpiry: '' });
		expect(banner()).toBeNull();
	});

	it('admins only: a person who is not an administrator never reads the status nor sees the banner', async () => {
		const read = await open({ secretExpiry: 'expired', secretExpiresOn: '2026-12-01' }, false);
		expect(read).not.toHaveBeenCalled();
		expect(banner()).toBeNull();
	});

	it('goes away when the person stops being an administrator after it was read', async () => {
		await open({ secretExpiry: 'expired', secretExpiresOn: '2026-12-01' });
		expect(banner()).not.toBeNull();
		session.user = { id: 1, username: 'alex', isAdmin: false } as User;
		await settle();
		expect(banner()).toBeNull();
	});

	it('elsewhere than Components: a link goes there, and "here" is not written', async () => {
		await open({ secretExpiry: 'soon', secretExpiresOn: '2027-03-01' });
		const link = banner()!.querySelector<HTMLAnchorElement>('[data-entra-banner-link]')!;
		expect(link.getAttribute('href')).toBe('/(app)/admin/components/entra#reglages');
		expect(link.textContent!.trim()).toBe(m.addon_entra_banner_link());
		expect(banner()!.textContent).toContain(
			m.addon_entra_banner_soon_elsewhere({ date: '1 mars 2027' })
		);
		expect(banner()!.textContent).not.toContain('ici');
	});

	it('on the page of Entra ID: no link, and "here" is true', async () => {
		nav.page.url = new URL('http://localhost/admin/components/entra');
		await open({ secretExpiry: 'soon', secretExpiresOn: '2027-03-01' });
		expect(banner()!.querySelector('[data-entra-banner-link]')).toBeNull();
		expect(banner()!.textContent).toContain(m.addon_entra_banner_soon({ date: '1 mars 2027' }));
		expect(banner()!.textContent).toContain('ici');
	});

	it('on the Components catalogue: the link is shown, and "here" is not written', async () => {
		nav.page.url = new URL('http://localhost/admin/components');
		await open({ secretExpiry: 'soon', secretExpiresOn: '2027-03-01' });
		const link = banner()!.querySelector<HTMLAnchorElement>('[data-entra-banner-link]')!;
		expect(link.getAttribute('href')).toBe('/(app)/admin/components/entra#reglages');
		expect(banner()!.textContent).toContain(
			m.addon_entra_banner_soon_elsewhere({ date: '1 mars 2027' })
		);
		expect(banner()!.textContent).not.toContain('ici');
	});

	it('on the page of another component: the link is shown', async () => {
		nav.page.url = new URL('http://localhost/admin/components/sso');
		await open({ secretExpiry: 'soon', secretExpiresOn: '2027-03-01' });
		expect(banner()!.querySelector('[data-entra-banner-link]')).not.toBeNull();
		expect(banner()!.textContent).not.toContain('ici');
	});

	it('expired: says what to do, with the link, on any other page', async () => {
		await open({ secretExpiry: 'expired', secretExpiresOn: '2026-12-01' });
		expect(banner()!.querySelector('[data-entra-banner-todo]')!.textContent).toBe(
			'Créez un nouveau secret dans Entra ID, saisissez-le dans Composants > Entra ID, puis enregistrez.'
		);
		expect(banner()!.querySelector('[data-entra-banner-link]')).not.toBeNull();
		expect(banner()!.textContent).not.toContain('ici');
	});
});
