import { mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { AccountSso as Status, User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { settle } from '#lib/directory/entra-testkit.ts';
import * as m from '#lib/paraglide/messages.js';
import AccountSso from './AccountSso.svelte';

const pageState = vi.hoisted(() => ({ url: new URL('http://localhost/account') }));
vi.mock('$app/state', () => ({ page: pageState }));

/* The card of Mon compte for an account the Entra ID sync made: it links itself, nothing to link or unlink. */
let instance: object | null = null;
const linked: Status = {
	enabled: true,
	label: 'Entra ID',
	linked: true,
	linkedAt: '2026-12-13T10:00:00Z',
	identity: 'alex@contoso.example',
	canLink: false,
	canUnlink: false,
	needsCode: false,
	passwordOff: false
};

async function open(kind: 'entra' | undefined) {
	session.user = { id: 1, username: 'alex', directoryKind: kind } as User;
	vi.spyOn(api.directory, 'accountSso').mockResolvedValue(linked);
	instance = mount(AccountSso, { target: document.body });
	await settle();
}
const intro = () => document.querySelector('[data-sso-intro]')!.textContent!.trim();

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	session.user = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the single sign-on card of an Entra ID account', () => {
	it('entra card: says the account comes from Entra ID, never "sso only"', async () => {
		await open('entra');
		expect(intro()).toBe(m.account_sso_entra_linked({ name: 'Entra ID' }));
		expect(intro()).toContain('linked at your first sign-in');
		expect(intro()).not.toContain('by the sync');
		expect(intro()).not.toBe(m.account_sso_sso_only({ name: 'Entra ID' }));
		expect(document.querySelector('[data-sso-link]')).toBeNull();
		expect(document.querySelector('[data-sso-unlink]')).toBeNull();
	});

	it('keeps the usual sentence for another account', async () => {
		await open(undefined);
		expect(intro()).toBe(m.account_sso_sso_only({ name: 'Entra ID' }));
	});
});
