import { describe, expect, it } from 'vitest';
import type { AdminAddon } from '#lib/api/types.ts';
import { rememberOpened, takeLastOpened } from './last-opened.ts';
import {
	countFor,
	directoryBlocked,
	emptyPending,
	requiredByOf,
	type PendingAddons
} from './model.ts';
import { sectionsOf } from './sections.ts';

/*
 * The small rules of the catalogue and of the page of a component (1.13.0):
 * the two directories that exclude each other, who can use a component,
 * the components that need it, the sections of its page, and the card that
 * gets the focus back.
 */

function addon(
	id: string,
	state: AdminAddon['state'],
	extra: Partial<AdminAddon> = {}
): AdminAddon {
	return {
		id,
		nameKey: `addon_${id}_name`,
		descriptionKey: `addon_${id}_description`,
		version: '1.0.0',
		state,
		lastError: state === 'error' ? 'it broke' : null,
		idleCost: { memoryBytes: 0, tasks: 0 },
		needsTools: false,
		addedAt: state === null ? null : '2026-12-01T10:00:00Z',
		audience: 'people',
		access: { everyone: true, users: [], groups: [], people: 18 },
		...extra
	};
}

const adding: PendingAddons = { entra: { action: 'add' } };

describe('directoryBlocked', () => {
	it('greys the directory while Entra ID is added, in error, or being added', () => {
		const ldap = addon('ldap', null);
		expect(directoryBlocked(ldap, [ldap, addon('entra', 'added')], emptyPending)).toBe('entra');
		expect(directoryBlocked(ldap, [ldap, addon('entra', 'error')], emptyPending)).toBe('entra');
		expect(directoryBlocked(ldap, [ldap, addon('entra', null)], adding)).toBe('entra');
		expect(directoryBlocked(ldap, [ldap, addon('entra', null)], emptyPending)).toBeNull();
		expect(directoryBlocked(ldap, [ldap, addon('entra', 'removed')], emptyPending)).toBeNull();
	});

	it('greys Entra ID while the directory is added or being added', () => {
		const entra = addon('entra', null);
		expect(directoryBlocked(entra, [entra, addon('ldap', 'added')], emptyPending)).toBe('ldap');
		expect(
			directoryBlocked(entra, [entra, addon('ldap', null)], { ldap: { action: 'add' } })
		).toBe('ldap');
		expect(directoryBlocked(entra, [entra, addon('ldap', null)], emptyPending)).toBeNull();
		// Its own pending add does not grey it.
		expect(directoryBlocked(entra, [entra, addon('ldap', null)], adding)).toBeNull();
	});

	it('greys no other component', () => {
		const sso = addon('sso', null);
		expect(
			directoryBlocked(
				sso,
				[sso, addon('entra', 'added'), addon('ldap', 'added')],
				emptyPending
			)
		).toBeNull();
	});
});

describe('countFor', () => {
	it('gives who can use a component that serves people', () => {
		expect(countFor(addon('notes', 'added'))).toEqual({ everyone: true, people: 18 });
		const some = addon('calendar', 'added', {
			access: { everyone: false, users: [], groups: [], people: 0 }
		});
		expect(countFor(some)).toEqual({ everyone: false, people: 0 });
	});

	it('gives nothing for a component that serves the server', () => {
		expect(countFor(addon('ldap', 'added', { audience: 'server', access: null }))).toBeNull();
	});
});

describe('requiredByOf', () => {
	it('reads the field, [] without it', () => {
		expect(requiredByOf(addon('calendar', 'added', { requiredBy: ['caldav'] }))).toEqual([
			'caldav'
		]);
		expect(requiredByOf(addon('calendar', 'added'))).toEqual([]);
	});
});

describe('sectionsOf', () => {
	it('gives a running component with a form its settings, test, sync, access and removal', () => {
		const entra = addon('entra', 'added', { audience: 'server', access: null });
		expect(sectionsOf(entra, 'running', true)).toEqual([
			'reglages',
			'test',
			'synchronisation',
			'retirer'
		]);
		expect(
			sectionsOf(addon('sso', 'added', { audience: 'server', access: null }), 'running', true)
		).toEqual(['reglages', 'test', 'retirer']);
		expect(sectionsOf(addon('notes', 'added'), 'running', false)).toEqual([
			'reglages',
			'acces',
			'retirer'
		]);
		expect(sectionsOf(addon('history', 'added'), 'will_configure', true)).toEqual([
			'reglages',
			'acces',
			'retirer'
		]);
	});

	it('hides the settings of a component in error, or whose removal is chosen', () => {
		expect(sectionsOf(addon('notes', 'error'), 'error', false)).toEqual(['acces', 'retirer']);
		expect(sectionsOf(addon('notes', 'added'), 'will_remove', false)).toEqual(['retirer']);
	});

	it('gives a component not added "Add", its list once the add is chosen, and the erase of data kept', () => {
		expect(sectionsOf(addon('notes', null), 'available', false)).toEqual(['ajouter']);
		expect(sectionsOf(addon('notes', null), 'will_add', false)).toEqual(['ajouter', 'acces']);
		expect(
			sectionsOf(addon('ldap', null, { audience: 'server', access: null }), 'will_add', true)
		).toEqual(['ajouter']);
		expect(sectionsOf(addon('notes', 'removed'), 'removed', false)).toEqual([
			'ajouter',
			'retirer'
		]);
	});
});

describe('the component opened last', () => {
	it('is given once, then forgotten', () => {
		expect(takeLastOpened()).toBeNull();
		rememberOpened('entra');
		rememberOpened('calendar');
		expect(takeLastOpened()).toBe('calendar');
		expect(takeLastOpened()).toBeNull();
	});
});
