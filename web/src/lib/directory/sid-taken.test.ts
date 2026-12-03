import { describe, expect, it } from 'vitest';
import type { DirectoryConflict } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { actionsOf, rowText } from './conflicts.ts';

const conflict = (over: Partial<DirectoryConflict>): DirectoryConflict => ({
	id: 1,
	kind: 'user',
	source: 'ldap',
	wantedName: 'tom',
	local: { id: 4, name: 'emma', isAdmin: false, source: 'ldap', directory: true },
	foundAt: '2026-12-03T08:00:00Z',
	ignored: false,
	sidTaken: true,
	...over
});

/*
 * #9: the "To link" list offers only what can work. A row whose SID
 * another directory account carries always got 409 conflict_stale on Link.
 */
describe('a SID already taken, or a name a directory account holds', () => {
	it('only offers Ignore when the SID is taken, and says why in one sentence', () => {
		const c = conflict({});
		expect(actionsOf(c)).toEqual(['ignore']);
		const text = rowText(c, 'The directory', 'a local account');
		expect(text).toBe(
			m.directory_row_sid_taken({ source: 'The directory', name: 'tom', holder: 'emma' })
		);
		expect(text).toContain('SID');
		expect(text).toContain('emma');
		// It says what frees the SID: deleting the account that holds it.
		expect(text).toMatch(/Delete .emma. if it is not coming back, or ignore this row/);
		expect(text).not.toMatch(/undefined|null/);
	});

	it('says it for a group whose SID a directory group carries too', () => {
		const c = conflict({
			kind: 'group',
			wantedName: 'crew',
			local: { id: 2, name: 'staff', isAdmin: false, directory: true }
		});
		expect(actionsOf(c)).toEqual(['ignore']);
		// A group's row gives no advice to delete: only an account is tested that way.
		const text = rowText(c, 'The directory', 'a local group');
		expect(text).toBe(
			m.directory_row_sid_taken_group({
				source: 'The directory',
				name: 'crew',
				holder: 'staff'
			})
		);
		expect(text).not.toBe(
			m.directory_row_sid_taken({ source: 'The directory', name: 'crew', holder: 'staff' })
		);
	});

	it('offers Rename and Ignore, not Link, when a directory account holds the name', () => {
		const c = conflict({
			wantedName: 'emma',
			sidTaken: false
		});
		expect(actionsOf(c)).toEqual(['rename', 'ignore']);
		expect(rowText(c, 'The directory', 'a local account')).toBe(
			m.directory_row_held_by_directory({
				source: 'The directory',
				name: 'emma',
				holder: 'emma'
			})
		);
	});

	it('keeps Link for a local account, and for a server that sends neither field', () => {
		expect(
			actionsOf(
				conflict({
					wantedName: 'alex',
					local: {
						id: 4,
						name: 'alex',
						isAdmin: false,
						source: 'local',
						directory: false
					},
					sidTaken: false
				})
			)
		).toEqual(['link', 'rename', 'ignore']);
		expect(
			actionsOf(
				conflict({ local: { id: 4, name: 'alex', isAdmin: false }, sidTaken: undefined })
			)
		).toEqual(['link', 'rename', 'ignore']);
	});

	it('has its words in French and in English', () => {
		const fr = m.directory_row_sid_taken(
			{ source: 'L’annuaire', name: 'tom', holder: 'emma' },
			{ locale: 'fr' }
		);
		expect(fr).toContain('Relier ne peut pas marcher');
		expect(fr).toContain(
			'Supprimez \u00ab\u00a0emma\u00a0\u00bb s\u2019il ne revient pas, ou ignorez cette ligne'
		);
		const en = m.directory_row_held_by_directory(
			{ source: 'The directory', name: 'emma', holder: 'emma' },
			{ locale: 'en' }
		);
		expect(en).toContain('Link cannot work');
	});
});
