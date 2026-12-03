import { quotaStateOf, rankEntries, watchEntries, OVERVIEW_TOP } from '../../admin/overview.ts';
import type { GroupsApi } from '../teams/groups.ts';
import type { OverviewApi } from '../teams/overview.ts';
import type { AdminOverview, OverviewEntry, User } from '../types.ts';
import type { MockTeamsContext } from './context.ts';

/*
 * The mock of api.teams.overview (#278), for `npm run dev:mock` and the tests:
 * the same rules as the contract (types.ts, "Teams: the overview of the
 * server"), kept in memory. It reads the people from the mock's context and
 * the groups and team spaces from the mock of api.teams.groups, so that what
 * the other pages show is what the overview adds up. This file belongs to #278 alone.
 */

const GB = 1024 ** 3;
const DISK_TOTAL = 2048 * GB;
/** What the demo keeps besides the files of the spaces: old versions and the trash. */
const VERSIONS_AND_TRASH = 1.1 * GB;
/** The demo server holds files older than 30 days, and grew by this much since. */
const GROWTH_30D = 38 * GB;

function userEntry(u: User): OverviewEntry {
	const e = u.effectiveQuota;
	const limit = e ? e.limitBytes : u.quotaBytes;
	return {
		kind: 'user',
		id: u.id,
		name: u.username,
		usedBytes: u.usedBytes,
		limitBytes: limit,
		state: quotaStateOf(u.usedBytes, limit, e?.alertPercent ?? 90, e?.fullMode ?? 'block')
	};
}

export function mockOverview(context: MockTeamsContext, groups: GroupsApi): OverviewApi {
	return {
		async get() {
			await context.delay();
			context.admin();
			const people = context.users();
			const users = people.map(userEntry);
			const used = new Map(people.map((u) => [u.id, u.usedBytes]));

			const groupEntries: OverviewEntry[] = [];
			for (const g of (await groups.listGroups()).groups) {
				const detail = await groups.getGroup(g.id);
				let sum = 0;
				for (const id of new Set(detail.members.map((member) => member.id)))
					sum += used.get(id) ?? 0;
				groupEntries.push({
					kind: 'group',
					id: g.id,
					name: g.name,
					usedBytes: sum,
					limitBytes: null,
					state: 'ok'
				});
			}

			const live = (await groups.listTeamSpaces()).spaces.filter((s) => s.deletedAt === null);
			const spaces: OverviewEntry[] = live.map((s) => ({
				kind: 'space',
				id: s.id,
				name: s.name,
				usedBytes: s.usedBytes,
				limitBytes: s.effectiveQuota.limitBytes,
				state: quotaStateOf(
					s.usedBytes,
					s.effectiveQuota.limitBytes,
					s.effectiveQuota.alertPercent,
					s.effectiveQuota.fullMode
				)
			}));

			const personalBytes = people.reduce((sum, u) => sum + u.usedBytes, 0);
			const teamBytes = live.reduce((sum, s) => sum + s.usedBytes, 0);
			const usedBytes = personalBytes + teamBytes + VERSIONS_AND_TRASH;
			const overview: AdminOverview = {
				disk: {
					totalBytes: DISK_TOTAL,
					usedBytes,
					freeBytes: DISK_TOTAL - usedBytes - 12 * GB,
					growth30dBytes: GROWTH_30D
				},
				split: { personalBytes, teamBytes, versionsAndTrashBytes: VERSIONS_AND_TRASH },
				topUsers: rankEntries(users, OVERVIEW_TOP),
				topGroups: rankEntries(groupEntries, OVERVIEW_TOP),
				teamSpaces: rankEntries(spaces, OVERVIEW_TOP),
				teamSpacesBytes: spaces.reduce((sum, e) => sum + e.usedBytes, 0),
				watch: watchEntries([
					...users.filter((e) => !people.find((u) => u.id === e.id)?.disabled),
					...spaces
				]),
				refused30d: { quota: 0, fileType: 0 },
				findings: []
			};
			return overview;
		}
	};
}
