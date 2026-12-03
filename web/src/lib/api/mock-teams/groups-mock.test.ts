import { describe, expect, it } from 'vitest';
import { ApiError } from '../client.ts';
import type { User } from '../types.ts';
import { mockGroups } from './groups.ts';

/*
 * The mock of groups and team spaces against the same cases as the Go tests
 * (teams_rules_test.go, admin_teams_test.go): the field rules, the order of
 * the checks (422 before 404), the field rules of `quota` (#274), the directory
 * group, the soft deletion and its 30 days.
 */
const DAY = 24 * 3600 * 1000;

function setup() {
	let clock = Date.UTC(2026, 10, 25);
	const people = [
		{ id: 1, username: 'admin', isAdmin: true, disabled: false, source: 'local' },
		{ id: 2, username: 'alex', isAdmin: false, disabled: false, source: 'local' }
	] as unknown as User[];
	const api = mockGroups({
		delay: async () => {},
		now: () => clock,
		users: () => people,
		signedIn: () => people[0],
		admin: () => people[0]
	});
	return { api, later: (days: number) => (clock += days * DAY) };
}

async function failure(promise: Promise<unknown>) {
	try {
		await promise;
	} catch (error) {
		if (error instanceof ApiError)
			return { status: error.status, code: error.code, fields: error.fields ?? {} };
		throw error;
	}
	throw new Error('no error');
}

describe('mock groups', () => {
	it('checks the name as the server does', async () => {
		const { api } = setup();
		expect((await failure(api.createGroup({ name: '  ' }))).fields).toEqual({
			name: 'required'
		});
		expect((await failure(api.createGroup({ name: 'é'.repeat(65) }))).fields).toEqual({
			name: 'too_long'
		});
		expect((await api.createGroup({ name: 'é'.repeat(64) })).name).toHaveLength(64);
		expect((await failure(api.createGroup({ name: 'a\u0007b' }))).fields).toEqual({
			name: 'invalid'
		});
		expect((await api.createGroup({ name: 'Ventes/Nord' })).name).toBe('Ventes/Nord');
		expect((await failure(api.createGroup({ name: ' rh ' }))).fields).toEqual({
			name: 'taken'
		});
		// Its own name in another case is not taken.
		expect((await api.updateGroup(1, { name: 'rh' })).name).toBe('rh');
	});

	it('checks the fields before the group', async () => {
		const { api } = setup();
		expect(await failure(api.updateGroup(999, { name: '' }))).toMatchObject({ status: 422 });
		expect(await failure(api.updateGroup(999, { name: 'X' }))).toMatchObject({
			status: 404,
			code: 'not_found'
		});
		expect(
			(await failure(api.updateGroup(1, { linkPermission: 'always' as never }))).fields
		).toEqual({ linkPermission: 'invalid' });
		expect((await failure(api.updateGroup(1, { memberIds: [99] }))).fields).toEqual({
			memberIds: 'invalid'
		});
	});

	it('saves the quota of a group and of a team space (#274)', async () => {
		const { api } = setup();
		const quota = {
			bytes: 1000,
			unlimited: false,
			alertPercent: 50,
			fullMode: 'warn' as const
		};
		expect((await api.createGroup({ name: 'Q', quota })).quota).toEqual(quota);
		const unlimited = { bytes: null, unlimited: true, alertPercent: null, fullMode: null };
		expect((await api.updateGroup(1, { quota: unlimited })).quota).toEqual(unlimited);
		expect((await api.updateGroup(1, { name: 'RH' })).quota).toEqual(unlimited);
		const space = await api.createTeamSpace({ name: 'Q', access: [], quota });
		expect(space.quota).toEqual(quota);
		expect(space.effectiveQuota).toMatchObject({
			limitBytes: 1000,
			source: 'own',
			alertPercent: 50,
			fullMode: 'warn',
			state: 'ok'
		});
		const none = await api.updateTeamSpace(space.id, {
			quota: { bytes: null, unlimited: false, alertPercent: null, fullMode: null }
		});
		expect(none.effectiveQuota).toMatchObject({
			limitBytes: null,
			source: 'none',
			state: 'ok'
		});
	});

	it('refuses a quota outside its rules', async () => {
		const { api } = setup();
		const base = { bytes: null, unlimited: false, alertPercent: null, fullMode: null };
		expect(
			(await failure(api.createGroup({ name: 'Q', quota: { ...base, bytes: -1 } }))).fields
		).toEqual({ 'quota.bytes': 'invalid' });
		expect(
			(await failure(api.updateGroup(1, { quota: { ...base, alertPercent: 0 } }))).fields
		).toEqual({ 'quota.alertPercent': 'invalid' });
		expect(
			(
				await failure(
					api.createTeamSpace({
						name: 'Q',
						access: [],
						quota: { ...base, unlimited: true }
					})
				)
			).fields
		).toEqual({ 'quota.unlimited': 'invalid' });
		expect(
			(
				await failure(
					api.updateTeamSpace(501, { quota: { ...base, fullMode: 'stop' as never } })
				)
			).fields
		).toEqual({ 'quota.fullMode': 'invalid' });
	});

	it('keeps a directory group', async () => {
		const { api } = setup();
		const ad = (await api.listGroups()).groups.find((g) => g.source === 'ldap')!;
		expect(ad).toBeDefined();
		expect(await failure(api.updateGroup(ad.id, { name: 'Other' }))).toMatchObject({
			status: 409,
			code: 'group_from_directory'
		});
		expect(await failure(api.updateGroup(ad.id, { memberIds: [] }))).toMatchObject({
			code: 'group_from_directory'
		});
		expect(await failure(api.deleteGroup(ad.id))).toMatchObject({
			code: 'group_from_directory'
		});
		expect((await api.updateGroup(ad.id, { linkPermission: 'allowed' })).linkPermission).toBe(
			'allowed'
		);
	});

	it('takes the access of a deleted group', async () => {
		const { api } = setup();
		await api.deleteGroup(1);
		const rh = (await api.listTeamSpaces()).spaces.find((s) => s.id === 501)!;
		expect(rh.access).toEqual([]);
		expect(await failure(api.getGroup(1))).toMatchObject({ status: 404 });
	});
});

describe('mock team spaces', () => {
	it('checks the name and the entries', async () => {
		const { api } = setup();
		expect((await failure(api.createTeamSpace({ name: 'A/B', access: [] }))).fields).toEqual({
			name: 'invalid'
		});
		expect((await failure(api.createTeamSpace({ name: 'compta', access: [] }))).fields).toEqual(
			{
				name: 'taken'
			}
		);
		const entry = (level: string) => ({
			principal: { kind: 'user' as const, id: 2 },
			level: level as never
		});
		expect(
			(await failure(api.createTeamSpace({ name: 'Ventes', access: [entry('owner')] })))
				.fields
		).toEqual({ access: 'invalid' });
		expect(
			(
				await failure(
					api.createTeamSpace({ name: 'Ventes', access: [entry('read'), entry('full')] })
				)
			).fields
		).toEqual({ access: 'invalid' });
		expect(await failure(api.updateTeamSpace(999, { name: '' }))).toMatchObject({
			status: 422
		});
		expect(await failure(api.updateTeamSpace(999, { name: 'X' }))).toMatchObject({
			status: 404
		});
	});

	it('deletes softly, then restores within 30 days', async () => {
		const { api, later } = setup();
		expect(await failure(api.deleteTeamSpace(501, { confirmName: 'R' }))).toMatchObject({
			code: 'space_confirm_mismatch'
		});
		await api.deleteTeamSpace(501, { confirmName: ' rh ' });
		expect(await failure(api.updateTeamSpace(501, { name: 'X' }))).toMatchObject({
			status: 404
		});
		expect(await failure(api.deleteTeamSpace(501, { confirmName: 'RH' }))).toMatchObject({
			status: 404
		});
		const other = await api.createTeamSpace({ name: 'rh', access: [] });
		expect(await failure(api.restoreTeamSpace(501))).toMatchObject({
			code: 'space_name_taken'
		});
		await api.updateTeamSpace(other.id, { name: 'RH 2' });
		expect((await api.restoreTeamSpace(501)).deletedAt).toBeNull();
		expect(await failure(api.restoreTeamSpace(501))).toMatchObject({ status: 404 });
		await api.deleteTeamSpace(501, { confirmName: 'RH' });
		later(30);
		expect(await failure(api.restoreTeamSpace(501))).toMatchObject({ status: 404 });
	});
});
