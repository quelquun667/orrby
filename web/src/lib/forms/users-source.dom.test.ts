import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { User } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { badgeSourceOf } from '#lib/directory/entra.ts';
import * as m from '#lib/paraglide/messages.js';
import { overwriteGetLocale } from '#lib/paraglide/runtime.js';
import UsersPage from './UsersPageHost.test-host.svelte';
import { pending } from './pending.svelte.ts';

/* Administration > Users: an account of the Entra ID sync reads "Entra ID", the AD/LDAP one still "LDAP". */
let instance: object | null = null;

const person = (id: number, username: string, patch: Partial<User>): User =>
	({
		id,
		username,
		isAdmin: false,
		disabled: false,
		source: 'local',
		quotaBytes: null,
		usedBytes: 0,
		createdAt: '2026-12-01T10:00:00Z',
		lastLoginAt: null,
		...patch
	}) as User;

beforeEach(() => {
	overwriteGetLocale(() => 'fr');
	session.user = person(1, 'alex', { isAdmin: true });
	vi.spyOn(api, 'listUsers').mockResolvedValue({
		users: [
			session.user,
			person(2, 'camille', { source: 'ldap', directoryKind: 'entra' }),
			person(3, 'emma', { source: 'ldap', directoryKind: 'ldap' }),
			person(4, 'sami', { source: 'ldap' })
		]
	} as never);
});
afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	pending.discard();
	session.user = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the source of an account', () => {
	it('chooses the badge by the kind of directory, not by the source alone', () => {
		expect(badgeSourceOf({ source: 'ldap', directoryKind: 'entra' })).toBe('entra');
		expect(badgeSourceOf({ source: 'ldap', directoryKind: 'ldap' })).toBe('ldap');
		expect(badgeSourceOf({ source: 'ldap' })).toBe('ldap');
		expect(badgeSourceOf({ source: 'oidc', directoryKind: 'entra' })).toBe('oidc');
	});

	it('entra: shows "Entra ID" for the sync accounts and "LDAP" for the others', async () => {
		instance = mount(UsersPage, { target: document.body });
		flushSync();
		await vi.waitFor(() => expect(document.body.textContent).toContain('camille'));
		const rowOf = (name: string) =>
			[...document.querySelectorAll('tr, li')].find((row) =>
				row.textContent?.includes(name)
			)!;
		expect(rowOf('camille').textContent).toContain(m.admin_source_entra());
		expect(rowOf('camille').textContent).not.toContain(m.admin_source_ldap());
		expect(rowOf('emma').textContent).toContain(m.admin_source_ldap());
		expect(rowOf('sami').textContent).toContain(m.admin_source_ldap());
	});
});
