import { describe, expect, it } from 'vitest';
import {
	groupStep,
	orderSteps,
	sameAccess,
	spaceStep,
	userGroupsPatch,
	withEntry,
	quotaInvalid,
	type GroupDraft,
	type SpaceDraft
} from './teams-pending.ts';
import { GB, quotaDraftOf } from './quotas.ts';

const noQuota = { bytes: null, unlimited: false, alertPercent: null, fullMode: null };

const group: GroupDraft = {
	key: 'g1',
	id: 1,
	name: 'RH',
	memberIds: [2, 3],
	linkPermission: 'default',
	quota: noQuota,
	quotaDraft: quotaDraftOf(noQuota),
	remove: false,
	readOnly: false
};

const space: SpaceDraft = {
	key: 's5',
	id: 5,
	name: 'Compta',
	access: [{ principal: { kind: 'group', id: 1 }, level: 'read' }],
	quota: noQuota,
	quotaDraft: quotaDraftOf(noQuota),
	remove: false,
	confirmName: '',
	deleted: false,
	restore: false
};

describe('groupStep', () => {
	it('sends nothing for an unchanged group, members in any order', () => {
		expect(groupStep(group, { ...group, memberIds: [3, 2] })).toBeNull();
	});
	it('sends only what changed', () => {
		expect(groupStep(group, { ...group, name: ' Paie ', memberIds: [2] })).toEqual({
			kind: 'update',
			key: 'g1',
			id: 1,
			request: { name: 'Paie', memberIds: [2] }
		});
		expect(groupStep(group, { ...group, linkPermission: 'forbidden' })).toEqual({
			kind: 'update',
			key: 'g1',
			id: 1,
			request: { linkPermission: 'forbidden' }
		});
	});
	it('never sends the name or members of a directory group', () => {
		const ldap = { ...group, readOnly: true };
		expect(groupStep(ldap, { ...ldap, name: 'X', memberIds: [] })).toBeNull();
	});
	it('creates a new group, deletes a marked one, forgets a new one marked', () => {
		const fresh = { ...group, key: 'new1', id: null, name: ' IT ' };
		expect(groupStep(undefined, fresh)).toEqual({
			kind: 'create',
			key: 'new1',
			request: { name: 'IT', memberIds: [2, 3], linkPermission: 'default' }
		});
		expect(groupStep(group, { ...group, remove: true })).toEqual({
			kind: 'delete',
			key: 'g1',
			id: 1
		});
		expect(groupStep(undefined, { ...fresh, remove: true })).toBeNull();
	});
});

describe('spaceStep', () => {
	it('sends the whole access list when it changed, nothing otherwise', () => {
		const access = withEntry(space.access, { kind: 'user', id: 4 }, 'write');
		expect(spaceStep(space, { ...space, access: [...space.access].reverse() })).toBeNull();
		expect(spaceStep(space, { ...space, access })).toEqual({
			kind: 'update',
			key: 's5',
			id: 5,
			request: { access }
		});
	});
	it('changes the level of an entry already there', () => {
		const access = withEntry(space.access, { kind: 'group', id: 1 }, 'full');
		expect(access).toEqual([{ principal: { kind: 'group', id: 1 }, level: 'full' }]);
		expect(sameAccess(access, space.access)).toBe(false);
	});
	it('deletes with the typed name, restores a deleted one, creates a new one', () => {
		expect(spaceStep(space, { ...space, remove: true, confirmName: 'compta' })).toEqual({
			kind: 'delete',
			key: 's5',
			id: 5,
			confirmName: 'compta'
		});
		const gone = { ...space, deleted: true };
		expect(spaceStep(gone, gone)).toBeNull();
		expect(spaceStep(gone, { ...gone, restore: true, name: 'X' })).toEqual({
			kind: 'restore',
			key: 's5',
			id: 5
		});
		expect(spaceStep(undefined, { ...space, id: null, key: 'new1', name: ' RH ' })).toEqual({
			kind: 'create',
			key: 'new1',
			request: { name: 'RH', access: space.access }
		});
	});
});

describe('orderSteps and userGroupsPatch', () => {
	it('runs deletions first and creations last', () => {
		const steps = orderSteps([
			{ kind: 'create' },
			null,
			{ kind: 'update' },
			{ kind: 'restore' },
			{ kind: 'delete' }
		]);
		expect(steps.map((s) => s.kind)).toEqual(['delete', 'update', 'restore', 'create']);
	});
	it('patches the groups of a person only when they changed', () => {
		expect(userGroupsPatch([1, 2], undefined)).toBeUndefined();
		expect(userGroupsPatch([1, 2], [2, 1])).toBeUndefined();
		expect(userGroupsPatch([1, 2], [3, 1])).toEqual({ groupIds: [1, 3] });
		expect(userGroupsPatch([1], [])).toEqual({ groupIds: [] });
	});
});

describe('the quota of a group and of a team space, behind "Save"', () => {
	const tenGb = { bytes: 10 * GB, unlimited: false, alertPercent: 80, fullMode: 'warn' as const };
	const limit = (gb: string, alert = '', mode: '' | 'block' | 'warn' = '') => ({
		choice: 'limit' as const,
		gb,
		alert,
		mode
	});

	it('sends nothing while the quota says what is saved', () => {
		const saved = { ...group, quota: tenGb, quotaDraft: quotaDraftOf(tenGb, 'fr') };
		expect(saved.quotaDraft.gb).toBe('10');
		expect(groupStep(saved, { ...saved, quotaDraft: limit('10,0', '80', 'warn') })).toBeNull();
	});

	it('sends the new quota of a group with what else changed', () => {
		expect(
			groupStep(group, { ...group, name: 'Paie', quotaDraft: limit('2,5', '90', 'block') })
		).toEqual({
			kind: 'update',
			key: 'g1',
			id: 1,
			request: {
				name: 'Paie',
				quota: { bytes: 2.5 * GB, unlimited: false, alertPercent: 90, fullMode: 'block' }
			}
		});
		expect(
			groupStep(group, { ...group, quotaDraft: { ...group.quotaDraft, choice: 'unlimited' } })
		).toEqual({
			kind: 'update',
			key: 'g1',
			id: 1,
			request: { quota: { bytes: null, unlimited: true, alertPercent: null, fullMode: null } }
		});
	});

	it('takes a quota away by going back to none', () => {
		const saved = { ...group, quota: tenGb, quotaDraft: quotaDraftOf(tenGb) };
		expect(
			groupStep(saved, { ...saved, quotaDraft: { ...saved.quotaDraft, choice: 'inherit' } })
		).toEqual({ kind: 'update', key: 'g1', id: 1, request: { quota: noQuota } });
	});

	it('creates a group or a space with its quota, and without one when none is set', () => {
		const fresh = { ...group, key: 'new1', id: null };
		expect(groupStep(undefined, fresh)).toEqual({
			kind: 'create',
			key: 'new1',
			request: { name: 'RH', memberIds: [2, 3], linkPermission: 'default' }
		});
		const step = spaceStep(undefined, {
			...space,
			key: 'new2',
			id: null,
			quotaDraft: limit('50')
		});
		expect(step?.kind === 'create' && step.request.quota).toEqual({
			bytes: 50 * GB,
			unlimited: false,
			alertPercent: null,
			fullMode: null
		});
	});

	it('sends the new quota of a space, and only it', () => {
		expect(spaceStep(space, { ...space, quotaDraft: limit('0,5', '75') })).toEqual({
			kind: 'update',
			key: 's5',
			id: 5,
			request: {
				quota: { bytes: 0.5 * GB, unlimited: false, alertPercent: 75, fullMode: null }
			}
		});
	});

	it('marks a quota that does not read, and sends it for the server to refuse', () => {
		const bad = { ...space, quotaDraft: limit('abc') };
		expect(quotaInvalid(bad)).toBe(true);
		expect(quotaInvalid({ ...space, quotaDraft: limit('3', '101') })).toBe(true);
		expect(quotaInvalid(space)).toBe(false);
		const step = spaceStep(space, bad);
		expect(step?.kind === 'update' && step.request.quota?.bytes).toBe(-1);
	});
});
