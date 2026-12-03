import type { AdminOverview, OverviewEntry, QuotaFullMode, QuotaState } from '#lib/api/types.ts';

/*
 * Administration > Overview (#278), as pure functions: the ranking, the watch
 * list and the states follow the server's rules (internal/quota/overview.go
 * and quota.go), so that the mock and the page say what the server says. One
 * test file pins both to the same cases.
 */

/** How many entries of each kind the overview lists. */
export const OVERVIEW_TOP = 10;

const byName = (a: string, b: string) => {
	const x = a.toLowerCase();
	const y = b.toLowerCase();
	return x < y ? -1 : x > y ? 1 : 0;
};

/**
 * The `n` entries that take the most room, largest first (a tie by name,
 * ignoring case, then by id), without the ones that take none.
 */
export function rankEntries(entries: readonly OverviewEntry[], n = OVERVIEW_TOP): OverviewEntry[] {
	return entries
		.filter((e) => e.usedBytes > 0)
		.sort((a, b) => b.usedBytes - a.usedBytes || byName(a.name, b.name) || a.id - b.id)
		.slice(0, Math.max(n, 0));
}

/** Used over limit; a limit of 0 is full whatever is used. */
function fill(e: OverviewEntry): number {
	if (e.limitBytes === null) return 0;
	return e.limitBytes <= 0 ? Number.POSITIVE_INFINITY : e.usedBytes / e.limitBytes;
}

/**
 * The people and the team spaces past their alert threshold, full or over (a
 * group is never listed: it has no limit of its own). 100 % and more first,
 * then the alerts; in each, the fullest first, then by name and id.
 */
export function watchEntries(entries: readonly OverviewEntry[]): OverviewEntry[] {
	const rank = (e: OverviewEntry) => (e.state === 'alert' ? 1 : 0);
	return entries
		.filter((e) => e.kind !== 'group' && e.limitBytes !== null && e.state !== 'ok')
		.sort(
			(a, b) =>
				rank(a) - rank(b) ||
				(fill(b) === fill(a) ? 0 : fill(b) > fill(a) ? 1 : -1) ||
				byName(a.name, b.name) ||
				a.id - b.id
		);
}

/** Where `used` bytes stand against a limit (Effective.State in internal/quota). */
export function quotaStateOf(
	used: number,
	limit: number | null,
	alertPercent: number,
	mode: QuotaFullMode
): QuotaState {
	if (limit === null) return 'ok';
	if (mode === 'block' && used >= limit) return 'full';
	if (mode === 'warn' && used > limit) return 'over';
	if (used >= limit || used * 100 >= alertPercent * limit) return 'alert';
	return 'ok';
}

/** The percentage of a limit that is used, rounded down so that 99.9 % never reads 100 %; null without a limit. */
export function entryPercent(e: Pick<OverviewEntry, 'usedBytes' | 'limitBytes'>): number | null {
	if (e.limitBytes === null) return null;
	if (e.limitBytes <= 0) return 100;
	return Math.floor((e.usedBytes * 100) / e.limitBytes);
}

/**
 * The share of the disk each part of the split takes, in percent of what the
 * files take (they add up to 100, or to 0 on an empty server), and the share
 * of the whole disk the files take (null when the disk is not measured).
 */
export function splitShares(overview: Pick<AdminOverview, 'disk' | 'split'>): {
	personal: number;
	team: number;
	other: number;
	ofDisk: number | null;
} {
	const { personalBytes, teamBytes, versionsAndTrashBytes } = overview.split;
	const sum = personalBytes + teamBytes + versionsAndTrashBytes;
	const share = (n: number) => (sum > 0 ? (n * 100) / sum : 0);
	const { totalBytes, usedBytes } = overview.disk;
	return {
		personal: share(personalBytes),
		team: share(teamBytes),
		other: share(versionsAndTrashBytes),
		ofDisk: totalBytes > 0 ? Math.min(100, (usedBytes * 100) / totalBytes) : null
	};
}

/** The tab that sets what an entry is about: people, groups or team spaces (route ids, for `resolve`). */
export function entryRoute(
	e: Pick<OverviewEntry, 'kind'>
): '/(app)/admin/users' | '/(app)/admin/groups' | '/(app)/admin/spaces' {
	return e.kind === 'user'
		? '/(app)/admin/users'
		: e.kind === 'group'
			? '/(app)/admin/groups'
			: '/(app)/admin/spaces';
}

/** True when the server records refused uploads (some were refused these 30 days). */
export function hasRefusals(overview: Pick<AdminOverview, 'refused30d'>): boolean {
	return overview.refused30d.quota + overview.refused30d.fileType > 0;
}
