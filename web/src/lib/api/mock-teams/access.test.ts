import { describe, expect, it } from 'vitest';
import { ApiError } from '../client.ts';
import type { AccessEntry, EntryLevel, User } from '../types.ts';
import {
	checkUpdate,
	copyInherited,
	effective,
	explain,
	inheritedOf,
	mayManage,
	mockAccess,
	type MockExplanation,
	type MockNode,
	type MockPerson,
	type MockSpace
} from './access.ts';

/*
 * The mock of the permissions follows the server: the cases of
 * internal/access/explain_test.go and change_test.go, run on the mock's
 * copy of the rules, then the mock's answers in the demo world.
 */

const [alex, sam, kim, admin] = [1, 2, 3, 4];
const [everyone, hr, trainees] = [10, 11, 12];
const people: Record<number, MockPerson> = {
	[alex]: { userId: alex, groupIds: [everyone, trainees], isAdmin: false },
	[sam]: { userId: sam, groupIds: [everyone, hr], isAdmin: false },
	[kim]: { userId: kim, groupIds: [], isAdmin: false },
	[admin]: { userId: admin, groupIds: [everyone], isAdmin: true }
};
const shared: MockSpace = { kind: 'shared' };
const mounted: MockSpace = { kind: 'mounted' };
const personal = (ownerId: number): MockSpace => ({ kind: 'personal', ownerId });

const user = (id: number, level: EntryLevel): AccessEntry => ({
	principal: { kind: 'user', id, name: `u${id}` },
	level
});
const group = (id: number, level: EntryLevel): AccessEntry => ({
	principal: { kind: 'group', id, name: `g${id}` },
	level
});
const inherits = (...entries: AccessEntry[]): MockNode => ({
	entries,
	inherit: true,
	hidden: false
});
const breaks = (...entries: AccessEntry[]): MockNode => ({
	entries,
	inherit: false,
	hidden: false
});
const root = (...entries: AccessEntry[]): MockNode => ({ entries, inherit: true, hidden: false });
const want = (w: Partial<MockExplanation>): MockExplanation => ({
	level: 'none',
	source: 'none',
	entry: null,
	at: -1,
	stopsAt: -1,
	groups: [],
	hidden: false,
	...w
});

describe('explain, as access.Explain', () => {
	const cases: [string, number, MockSpace, MockNode[], MockExplanation][] = [
		['nothing', kim, shared, [inherits(), root(group(everyone, 'read'))], want({})],
		[
			'a group entry on the root',
			alex,
			shared,
			[inherits(), inherits(), root(group(everyone, 'read'))],
			want({
				level: 'read',
				source: 'entry',
				entry: group(everyone, 'read'),
				at: 2,
				groups: [everyone]
			})
		],
		[
			'the highest level wins, wherever it is',
			alex,
			shared,
			[inherits(group(trainees, 'read')), inherits(), root(group(everyone, 'write'))],
			want({
				level: 'write',
				source: 'entry',
				entry: group(everyone, 'write'),
				at: 2,
				groups: [trainees, everyone]
			})
		],
		[
			'at the same level the nearest node wins',
			alex,
			shared,
			[inherits(), inherits(group(trainees, 'write')), root(user(alex, 'write'))],
			want({
				level: 'write',
				source: 'entry',
				entry: group(trainees, 'write'),
				at: 1,
				groups: [trainees]
			})
		],
		[
			"on one node the person's own entry wins over a group's",
			alex,
			shared,
			[inherits(group(everyone, 'full'), user(alex, 'full')), root()],
			want({
				level: 'full',
				source: 'entry',
				entry: user(alex, 'full'),
				at: 0,
				groups: [everyone]
			})
		],
		[
			'a cut stops the walk, and groups above it do not play',
			sam,
			shared,
			[
				inherits(),
				breaks(group(hr, 'read')),
				inherits(group(everyone, 'full')),
				root(group(everyone, 'full'))
			],
			want({
				level: 'read',
				source: 'entry',
				entry: group(hr, 'read'),
				at: 1,
				stopsAt: 1,
				groups: [hr]
			})
		],
		[
			'a cut on the node itself with nothing for the person',
			alex,
			shared,
			[breaks(user(sam, 'full')), root(group(everyone, 'write'))],
			want({ stopsAt: 0 })
		],
		[
			"the root's flag is ignored",
			alex,
			shared,
			[inherits(), { entries: [user(alex, 'drop')], inherit: false, hidden: false }],
			want({ level: 'drop', source: 'entry', entry: user(alex, 'drop'), at: 1 })
		],
		[
			'the owner of a personal space',
			alex,
			personal(alex),
			[breaks(), root()],
			want({ level: 'full', source: 'owner', stopsAt: 0 })
		],
		[
			'someone else in a personal space, an admin included',
			admin,
			personal(alex),
			[inherits(group(everyone, 'full')), root()],
			want({ groups: [everyone] })
		],
		[
			'an admin on a mounted space',
			admin,
			mounted,
			[breaks(), root()],
			want({ level: 'full', source: 'admin', stopsAt: 0 })
		],
		[
			'an admin without the admin flag (an API token) has only their entries',
			kim,
			mounted,
			[inherits(user(kim, 'read')), root()],
			want({ level: 'read', source: 'entry', entry: user(kim, 'read'), at: 0 })
		],
		[
			'hidden from a person without access',
			kim,
			shared,
			[inherits(), { entries: [user(alex, 'read')], inherit: false, hidden: true }, root()],
			want({ stopsAt: 1, hidden: true })
		],
		[
			'a hidden folder is not hidden from a person with access',
			alex,
			shared,
			[{ entries: [], inherit: true, hidden: true }, root(user(alex, 'read'))],
			want({ level: 'read', source: 'entry', entry: user(alex, 'read'), at: 1 })
		]
	];
	it.each(cases)('%s', (_, p, s, chain, w) => {
		expect(explain(people[p], s, chain)).toEqual(w);
	});
});

describe('mayManage, inheritedOf and copyInherited, as change.go', () => {
	it('MayManage', () => {
		const chain = [inherits(user(alex, 'full')), root(group(everyone, 'write'))];
		expect(mayManage(people[alex], shared, chain)).toBe(true);
		expect(mayManage(people[sam], shared, chain)).toBe(false);
		expect(mayManage(people[kim], mounted, chain)).toBe(false);
		expect(mayManage(people[admin], mounted, chain)).toBe(true);
		expect(
			mayManage({ userId: admin, groupIds: [everyone], isAdmin: false }, mounted, chain)
		).toBe(false);
		expect(mayManage(people[alex], personal(alex), chain)).toBe(false);
		expect(mayManage(people[admin], personal(alex), chain)).toBe(false);
	});

	it('Inherited', () => {
		const got = inheritedOf([
			inherits(user(kim, 'read')),
			inherits(group(hr, 'write')),
			breaks(user(sam, 'full'), group(everyone, 'read')),
			root(group(everyone, 'full'))
		]);
		expect(got).toEqual({
			entries: [group(hr, 'write'), user(sam, 'full'), group(everyone, 'read')],
			at: [1, 2, 2]
		});
		expect(inheritedOf([breaks(user(kim, 'read')), root(user(sam, 'full'))]).entries).toEqual(
			[]
		);
		expect(inheritedOf([root(user(sam, 'full'))]).entries).toEqual([]);
		expect(inheritedOf([inherits(), inherits(), root(user(sam, 'full'))]).entries).toEqual([
			user(sam, 'full')
		]);
	});

	it('CopyInherited keeps the highest level and copies no "none"', () => {
		const own = [user(alex, 'read')];
		const inherited = [
			user(alex, 'full'),
			group(hr, 'read'),
			group(hr, 'write'),
			user(kim, 'none'),
			group(everyone, 'drop'),
			group(trainees, 'write')
		];
		expect(copyInherited(own, inherited)).toEqual([
			user(alex, 'read'),
			group(hr, 'write'),
			group(everyone, 'drop'),
			group(trainees, 'write')
		]);
		const before = [
			inherits(...own),
			inherits(...inherited.slice(1, 3)),
			root(...inherited.slice(3))
		];
		const after = [breaks(...copyInherited(own, inheritedOf(before).entries)), root()];
		expect(effective(people[alex], shared, after)).toBe('write');
		for (const id of [sam, kim, admin]) {
			expect(effective(people[id], shared, after)).toBe(
				effective(people[id], shared, before)
			);
		}
	});
});

describe('checkUpdate, in the order of the server', () => {
	const find = (kind: string, id: number) =>
		id < 100 ? { kind: kind as 'user', id, name: `p${id}` } : undefined;
	const chain = [inherits(), root(group(everyone, 'write'))];
	const fails = (f: () => unknown) => {
		try {
			f();
		} catch (e) {
			return e instanceof ApiError
				? `${e.status} ${Object.keys(e.fields ?? {}).join()}`
				: 'other';
		}
		return 'passed';
	};
	it('403 first, then the flags, the entries, and onCut last', () => {
		const bad = {
			inherit: false,
			hidden: false,
			entries: [{ principal: { kind: 'user' as const, id: 1 }, level: 'none' as never }]
		};
		expect(fails(() => checkUpdate(false, { inherit: true, chain }, bad, find))).toBe('403 ');
		expect(
			fails(() => checkUpdate(true, { inherit: true, chain }, { entries: [] }, find))
		).toBe('422 inherit');
		expect(fails(() => checkUpdate(true, { inherit: true, chain }, bad, find))).toBe(
			'422 entries'
		);
		expect(
			fails(() => checkUpdate(true, { inherit: true, chain }, { ...bad, entries: [] }, find))
		).toBe('422 onCut');
		const twice = [
			{ principal: { kind: 'user' as const, id: 1 }, level: 'read' as const },
			{ principal: { kind: 'user' as const, id: 1 }, level: 'write' as const }
		];
		expect(
			fails(() =>
				checkUpdate(
					true,
					{ inherit: true, chain },
					{ inherit: true, hidden: false, entries: twice },
					find
				)
			)
		).toBe('422 entries');
		const unknown = [{ principal: { kind: 'user' as const, id: 999 }, level: 'read' as const }];
		expect(
			fails(() =>
				checkUpdate(
					true,
					{ inherit: true, chain },
					{ inherit: true, hidden: false, entries: unknown },
					find
				)
			)
		).toBe('422 entries');
		expect(
			checkUpdate(
				true,
				{ inherit: true, chain },
				{ inherit: false, hidden: false, entries: [], onCut: 'copy' },
				find
			)
		).toEqual([group(everyone, 'write')]);
	});
});

describe('the mock in its demo world', () => {
	const users = [
		{ id: 1, username: 'alex', isAdmin: true, disabled: false },
		{ id: 2, username: 'camille', isAdmin: false, disabled: false },
		{ id: 3, username: 'sami', isAdmin: false, disabled: false }
	] as User[];
	let me = users[0];
	const api = mockAccess({
		delay: async () => {},
		now: () => 0,
		users: () => users,
		signedIn: () => me,
		admin: () => me
	});

	it('gives a reader their own level only, in a team space', async () => {
		me = users[1];
		expect(await api.nodeAccess('n1')).toEqual({
			nodeId: 'n1',
			spaceId: 10,
			canChange: false,
			level: 'read'
		});
		await expect(api.explainAccess('n1', 3)).rejects.toMatchObject({ status: 403 });
		await expect(api.principals('')).rejects.toMatchObject({ status: 403 });
	});

	it('lets an administrator change, refuses "none", and explains by membership', async () => {
		me = users[0];
		const a = await api.nodeAccess('n1');
		expect(a.canChange && a.spaceId === 10 && a.inherited.length === 2).toBe(true);
		await expect(
			api.updateNodeAccess('n1', {
				inherit: true,
				hidden: false,
				entries: [{ principal: { kind: 'user', id: 3 }, level: 'none' as never }]
			})
		).rejects.toMatchObject({ status: 422, fields: { entries: 'invalid' } });
		const camille = await api.explainAccess('n1', 2);
		expect(camille).toMatchObject({ level: 'read', groups: [{ id: 2, name: 'Compta' }] });
		expect(camille.source).toMatchObject({
			kind: 'entry',
			principal: { kind: 'group', name: 'Compta' },
			fromName: 'Projets'
		});
		await api.updateNodeAccess('n1', {
			inherit: false,
			hidden: true,
			entries: [{ principal: { kind: 'user', id: 3 }, level: 'full' }],
			onCut: 'empty'
		});
		me = users[1];
		await expect(api.nodeAccess('n1')).rejects.toMatchObject({ status: 404 });
		me = users[2];
		expect(await api.nodeAccess('n1')).toMatchObject({ canChange: true, level: 'full' });
	});
});
