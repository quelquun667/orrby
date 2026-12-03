import { describe, expect, it } from 'vitest';
import { ApiError } from '../client.ts';
import type { User } from '../types.ts';
import { mockGroups } from './groups.ts';
import { mockOverview } from './overview.ts';

/*
 * The mock of the overview against the rules of internal/api/admin_overview.go:
 * administrators only, the ranking, the watch list without disabled accounts
 * or groups, a group is the sum of its members' personal spaces, a deleted
 * team space is left out.
 */
const GB = 1024 ** 3;

function person(id: number, username: string, usedGb: number, extra: Partial<User> = {}): User {
	return {
		id,
		username,
		isAdmin: id === 1,
		disabled: false,
		source: 'local',
		quotaBytes: null,
		usedBytes: usedGb * GB,
		...extra
	} as unknown as User;
}

function setup(people: User[], signedIn = people[0]) {
	const context = {
		delay: async () => {},
		now: () => Date.UTC(2026, 10, 25),
		users: () => people,
		signedIn: () => signedIn,
		admin: () => {
			if (!signedIn.isAdmin) throw new ApiError(403, 'forbidden', 'Administrators only.');
			return signedIn;
		}
	};
	const groups = mockGroups(context);
	return { groups, overview: mockOverview(context, groups) };
}

describe('mock overview', () => {
	it('is for administrators only', async () => {
		const { overview } = setup(
			[person(1, 'admin', 0), person(2, 'alex', 1)],
			person(2, 'alex', 1)
		);
		await expect(overview.get()).rejects.toMatchObject({ status: 403 });
	});

	it('ranks the people, with their quota state', async () => {
		const full = {
			quotaBytes: 10 * GB,
			effectiveQuota: {
				limitBytes: 10 * GB,
				source: 'own' as const,
				alertPercent: 90,
				fullMode: 'block' as const,
				usedBytes: 0,
				state: 'ok' as const
			}
		};
		const { overview } = setup([
			person(1, 'admin', 0),
			person(2, 'alex', 9.5, full),
			person(3, 'camille', 4),
			person(4, 'inactive', 10, { ...full, disabled: true })
		]);
		const got = await overview.get();
		expect(got.topUsers.map((e) => [e.name, e.state])).toEqual([
			['inactive', 'full'],
			['alex', 'alert'],
			['camille', 'ok']
		]);
		// A disabled account is ranked but not watched.
		expect(got.watch.filter((e) => e.kind === 'user').map((e) => e.name)).toEqual(['alex']);
		expect(got.split.personalBytes).toBe(23.5 * GB);
	});

	it('adds the members of a group once, and never watches a group', async () => {
		const { overview, groups } = setup([
			person(1, 'admin', 1),
			person(2, 'alex', 2),
			person(3, 'camille', 4)
		]);
		const got = await overview.get();
		const list = (await groups.listGroups()).groups;
		const sum = async (name: string) => {
			const g = list.find((x) => x.name === name);
			const detail = await groups.getGroup(g!.id);
			const used = new Map([
				[1, 1],
				[2, 2],
				[3, 4]
			]);
			return detail.members.reduce((s, m) => s + (used.get(m.id) ?? 0), 0) * GB;
		};
		for (const g of got.topGroups) {
			expect(g.kind).toBe('group');
			expect(g.limitBytes).toBeNull();
			expect(g.usedBytes).toBe(await sum(g.name));
		}
		expect(got.watch.some((e) => e.kind === 'group')).toBe(false);
	});

	it('leaves a deleted team space out, and adds up the others', async () => {
		const { overview, groups } = setup([person(1, 'admin', 0)]);
		const before = await overview.get();
		const spaces = (await groups.listTeamSpaces()).spaces;
		const alive = spaces.filter((s) => s.deletedAt === null);
		expect(alive.length).toBeGreaterThan(1);
		const gone = alive[0];
		await groups.deleteTeamSpace(gone.id, { confirmName: gone.name });
		const after = await overview.get();
		expect(after.teamSpaces.map((e) => e.id)).not.toContain(gone.id);
		expect(after.split.teamBytes).toBe(before.split.teamBytes - gone.usedBytes);
		expect(after.disk.usedBytes).toBe(
			after.split.personalBytes + after.split.teamBytes + after.split.versionsAndTrashBytes
		);
		expect(after.refused30d).toEqual({ quota: 0, fileType: 0 });
		expect(after.findings).toEqual([]);
	});
});
