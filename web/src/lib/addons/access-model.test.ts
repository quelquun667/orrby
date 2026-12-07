import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import type { AddonAccess, AdminAddon, ServerErrorCode } from '#lib/api/types.ts';
import {
	accessDraftOf,
	accessFailure,
	accessRequest,
	accessToSend,
	addEntry,
	cardStatus,
	MAX_ACCESS_ENTRIES,
	noAccess,
	removeEntry,
	sameAccess,
	setAccess,
	showsAccess,
	type AccessDraft
} from './model.ts';

/*
 * Who can use a component (#78), as pure functions: the draft a card holds,
 * when it counts as a change, the body it sends, and how a refusal reads.
 */
const everyone: AddonAccess = { everyone: true, users: [], groups: [], people: 4 };
const chosen: AddonAccess = {
	everyone: false,
	users: [{ id: 3, name: 'alex', disabled: false }],
	groups: [{ id: 2, name: 'Compta', source: 'local' }],
	people: 2
};

function addon(access: AddonAccess | null, state: AdminAddon['state'] = 'added'): AdminAddon {
	return {
		id: 'notes',
		nameKey: 'addon_notes_name',
		descriptionKey: 'addon_notes_description',
		version: '1.0.0',
		state,
		lastError: null,
		idleCost: { memoryBytes: 0, tasks: 0 },
		needsTools: false,
		addedAt: state === null ? null : '2026-12-01T10:00:00Z',
		audience: access === null ? 'server' : 'people',
		access
	};
}

const alex = { id: 3, name: 'alex', disabled: false };
const compta = { id: 2, name: 'Compta', source: 'local' as const };

describe('a draft of who can use a component', () => {
	it('is not pending while it equals what is stored', () => {
		const a = addon(chosen);
		expect(setAccess(noAccess, a, accessDraftOf(chosen))).toBe(noAccess);
		const changed = setAccess(noAccess, a, removeEntry(accessDraftOf(chosen), 'user', 3));
		expect(accessToSend(changed)).toEqual(['notes']);
		// Back to what is stored: dropped again.
		expect(accessToSend(setAccess(changed, a, accessDraftOf(chosen)))).toEqual([]);
	});

	it('starts from "Everyone" for a component with no rule, and sends nothing for it', () => {
		const a = addon(everyone);
		expect(setAccess(noAccess, a, accessDraftOf(everyone))).toBe(noAccess);
		// "Everyone" with leftovers of a chosen list is still "Everyone".
		const leftovers: AccessDraft = { everyone: true, users: [alex], groups: [compta] };
		expect(sameAccess(leftovers, accessDraftOf(everyone))).toBe(true);
		expect(setAccess(noAccess, a, leftovers)).toBe(noAccess);
	});

	it('sends no entry with "Everyone", the server refuses both', () => {
		expect(accessRequest({ everyone: true, users: [alex], groups: [compta] })).toEqual({
			everyone: true,
			users: [],
			groups: []
		});
		expect(accessRequest({ everyone: false, users: [alex], groups: [compta] })).toEqual({
			everyone: false,
			users: [3],
			groups: [2]
		});
		// An empty chosen list stays empty: "nobody", not "everyone".
		expect(accessRequest({ everyone: false, users: [], groups: [] }).everyone).toBe(false);
	});

	it('adds a group or a person once, and no more than 200 together', () => {
		const empty: AccessDraft = { everyone: false, users: [], groups: [] };
		const one = addEntry(empty, { kind: 'user', person: alex });
		expect(addEntry(one, { kind: 'user', person: alex })).toBe(one);
		// Adding to "Everyone" chooses: the list is the rule then.
		expect(
			addEntry({ ...empty, everyone: true }, { kind: 'group', group: compta }).everyone
		).toBe(false);
		let full = empty;
		for (let i = 1; i <= MAX_ACCESS_ENTRIES; i++) {
			full = addEntry(full, {
				kind: 'user',
				person: { id: 100 + i, name: `u${i}`, disabled: false }
			});
		}
		expect(full.users).toHaveLength(MAX_ACCESS_ENTRIES);
		expect(addEntry(full, { kind: 'group', group: compta })).toBe(full);
	});

	it('is shown for a component that serves people, added or being added, never for the server', () => {
		expect(showsAccess(addon(everyone), 'running')).toBe(true);
		expect(showsAccess(addon(everyone), 'error')).toBe(true);
		expect(showsAccess(addon(everyone), 'waiting_tools')).toBe(true);
		expect(showsAccess(addon(everyone, null), 'will_add')).toBe(true);
		expect(showsAccess(addon(everyone, null), 'available')).toBe(false);
		expect(showsAccess(addon(everyone, 'removed'), 'removed')).toBe(false);
		expect(showsAccess(addon(everyone), 'will_remove')).toBe(false);
		expect(showsAccess(addon(null), 'running')).toBe(false);
	});

	it('is shown for a component of the people whose rule could not be read: it decides by the audience (D-1)', () => {
		const unreadable = { ...addon(everyone), access: null };
		expect(showsAccess(unreadable, 'running')).toBe(true);
		expect(showsAccess(unreadable, 'will_add')).toBe(true);
		expect(showsAccess(unreadable, 'will_remove')).toBe(false);
		expect(showsAccess({ ...addon(null), access: null }, 'running')).toBe(false);
	});

	it('marks a running card whose list changed', () => {
		const a = addon(everyone);
		const pending = setAccess(noAccess, a, { everyone: false, users: [], groups: [] });
		expect(cardStatus(a, {}, {}, pending)).toBe('will_configure');
		expect(cardStatus(a, {}, {}, noAccess)).toBe('running');
	});

	it('reads a refusal as the field it names', () => {
		const refused = (status: number, code: ServerErrorCode, fields?: Record<string, string>) =>
			accessFailure(new ApiError(status, code, 'x', { fields: fields as never }));
		expect(refused(422, 'validation', { users: 'unknown' }).kind).toBe('unknown');
		expect(refused(422, 'validation', { groups: 'unknown' }).kind).toBe('unknown');
		expect(refused(422, 'validation', { entries: 'too_many' }).kind).toBe('too_many');
		expect(refused(400, 'addon_for_server').kind).toBe('gone');
		// A component this Orrby does not know is not the same as one that serves the server (W-6).
		expect(refused(404, 'addon_not_found').kind).toBe('not_found');
		expect(refused(401, 'unauthenticated').kind).toBe('session');
		expect(accessFailure(new ApiError(0, 'network', 'x')).kind).toBe('network');
		expect(accessFailure(new Error('boom')).kind).toBe('other');
	});
});
