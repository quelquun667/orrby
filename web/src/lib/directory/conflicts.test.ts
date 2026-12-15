import { describe, expect, it } from 'vitest';
import type { DirectoryConflict } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { ApiError } from '#lib/api/client.ts';
import {
	actionsOf,
	activeDirectory,
	linkRemoved,
	refusalOf,
	refusalText,
	rowText,
	sourceWordOf
} from './conflicts.ts';

const conflict = (over: Partial<DirectoryConflict>): DirectoryConflict => ({
	id: 1,
	kind: 'user',
	source: 'ldap',
	wantedName: 'alex',
	local: { id: 4, name: 'alex', isAdmin: false },
	foundAt: '2026-11-26T08:00:00Z',
	ignored: false,
	...over
});

describe('the notice of the Users page', () => {
	it('says one name in the singular', () => {
		expect(m.directory_notice({ count: 1 }, { locale: 'fr' })).toBe(
			'1 nom est déjà pris dans Orrby.'
		);
		expect(m.directory_notice({ count: 3 }, { locale: 'en' })).toBe(
			'3 names are already taken in Orrby.'
		);
	});

	it('does not say "of the directory": single sign-on conflicts are counted too', () => {
		for (const locale of ['fr', 'en'] as const) {
			for (const count of [1, 2]) {
				expect(m.directory_notice({ count }, { locale })).not.toMatch(
					/annuaire|directory/i
				);
			}
		}
		expect(m.directory_notice({ count: 2 }, { locale: 'fr' })).toBe(
			'2 noms sont déjà pris dans Orrby.'
		);
		expect(m.directory_notice({ count: 1 }, { locale: 'en' })).toBe(
			'1 name is already taken in Orrby.'
		);
	});
});

describe('a conflict without a local account or group (#306)', () => {
	it('offers Link, Rename and Ignore when a local one holds the name', () => {
		expect(actionsOf(conflict({}))).toEqual(['link', 'rename', 'ignore']);
		expect(rowText(conflict({}), 'The directory', 'a local account')).toBe(
			m.directory_row({ source: 'The directory', name: 'alex', kind: 'a local account' })
		);
	});

	it('only offers Ignore for a reserved name, and says why in words', () => {
		const reserved = conflict({ wantedName: 'admin', local: null });
		expect(actionsOf(reserved)).toEqual(['ignore']);
		const text = rowText(reserved, 'The directory', 'a local account');
		expect(text).toBe(m.directory_row_reserved({ source: 'The directory', name: 'admin' }));
		expect(text).not.toMatch(/undefined|null|«\s*»|“\s*”/);
	});

	it('says why a name Orrby refuses is listed, never "reserved" (#329)', () => {
		for (const name of ['2nd-line', 'jo', 'josé.martin', 'a'.repeat(33)]) {
			const refused = conflict({ wantedName: name, local: null });
			expect(actionsOf(refused)).toEqual(['ignore']);
			expect(rowText(refused, 'The directory', 'a local account')).toBe(
				m.directory_row_refused({ source: 'The directory', name })
			);
		}
		expect(
			m.directory_row_refused({ source: 'L’annuaire', name: 'jo' }, { locale: 'fr' })
		).toContain('Changez-le à la source');
	});

	it('only offers Ignore for a group no local one holds any more', () => {
		const group = conflict({ kind: 'group', wantedName: 'Compta', local: null });
		expect(actionsOf(group)).toEqual(['ignore']);
		const text = rowText(group, 'The directory', 'a local group');
		expect(text).toBe(m.directory_row_no_local({ source: 'The directory', name: 'Compta' }));
		expect(text).not.toMatch(/undefined|null/);
	});
});

describe('a directory conflict on an account the SSO created (v0.7)', () => {
	it('says that linking erases its SSO identities', () => {
		const sso = conflict({
			source: 'ldap',
			local: { id: 4, name: 'sam', isAdmin: false, source: 'oidc' }
		});
		expect(rowText(sso, 'The directory', 'a local account')).toContain(
			m.directory_row_local_sso()
		);
		expect(actionsOf(sso)).toEqual(['link', 'rename', 'ignore']);
		const plain = conflict({
			source: 'ldap',
			local: { id: 4, name: 'sam', isAdmin: false, source: 'local' }
		});
		expect(rowText(plain, 'The directory', 'a local account')).not.toContain(
			m.directory_row_local_sso()
		);
	});
});

describe('a conflict of single sign-on (v0.7)', () => {
	it('only offers "Ignore", and says the person links it from their account', () => {
		const sso = conflict({ source: 'oidc' });
		expect(actionsOf(sso)).toEqual(['ignore']);
		expect(rowText(sso, 'Single sign-on', 'a local account')).toContain(
			m.directory_row_oidc_self()
		);
		// Reserved, without a local account: "Ignore" only, as before.
		expect(actionsOf(conflict({ source: 'oidc', local: null }))).toEqual(['ignore']);
		// The directory's conflict still offers "Link" and "Rename".
		expect(actionsOf(conflict({ source: 'ldap' }))).toEqual(['link', 'rename', 'ignore']);
	});
});

describe('a link refused while an account is being deleted (#329)', () => {
	it('says the deletion is under way, not that the link failed', () => {
		const refusal = refusalOf(new ApiError(409, 'user_deletion_running', ''));
		expect(refusal).toBe('deleting');
		expect(refusalText(refusal)).toBe(m.admin_error_deletion_running());
		expect(refusalText(refusal)).not.toBe(m.directory_failed());
	});
	it('keeps the rescue administrator and the other refusals as they were', () => {
		expect(refusalOf(new ApiError(409, 'rescue_admin', ''))).toBe('rescue');
		expect(refusalOf(new ApiError(409, 'conflict', ''))).toBe('other');
	});
});

describe('the rows of an Entra ID sync (1.11.0)', () => {
	const entra = conflict({ directoryKind: 'entra' });

	it('names the directory of a row, Entra ID or the AD/LDAP one', () => {
		expect(sourceWordOf(entra, 'L’annuaire')).toBe(m.directory_source_entra());
		expect(sourceWordOf(conflict({}), 'L’annuaire')).toBe('L’annuaire');
		expect(sourceWordOf(conflict({ source: 'oidc' }), 'L’annuaire')).toBe(
			m.directory_source_oidc()
		);
	});

	it('knows the directory that is added', () => {
		expect(activeDirectory(['notes', 'entra', 'sso'])).toBe('entra');
		expect(activeDirectory(['ldap'])).toBe('ldap');
		expect(activeDirectory(['notes'])).toBeNull();
	});

	it('cannot link a row of a directory that is no longer the one added, but can with none to say', () => {
		expect(linkRemoved(conflict({}), 'entra')).toBe(true);
		expect(linkRemoved(entra, 'ldap')).toBe(true);
		expect(linkRemoved(entra, 'entra')).toBe(false);
		expect(linkRemoved(conflict({}), 'ldap')).toBe(false);
		expect(linkRemoved(entra, null)).toBe(false);
		expect(linkRemoved(conflict({ source: 'oidc' }), 'entra')).toBe(false);
	});

	it('says where a guest name comes from', () => {
		const guest = conflict({
			directoryKind: 'entra',
			guest: true,
			origin: 'visiteur@gmail.com'
		});
		expect(rowText(guest, m.directory_source_entra(), 'un compte local')).toContain(
			m.directory_conflict_guest({ origin: 'visiteur@gmail.com' })
		);
	});

	it('tells the two new refusals in words', () => {
		const removed = new ApiError(409, 'conflict_directory_removed', 'x');
		const guest = new ApiError(409, 'conflict_guest_admin', 'x');
		expect(refusalText(refusalOf(removed))).toBe(m.conflict_directory_removed());
		expect(refusalText(refusalOf(guest))).toBe(m.conflict_guest_admin());
	});
});
