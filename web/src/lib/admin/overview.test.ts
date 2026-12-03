import { describe, expect, it } from 'vitest';
import type { OverviewEntry } from '#lib/api/types.ts';
import {
	entryPercent,
	entryRoute,
	hasRefusals,
	quotaStateOf,
	rankEntries,
	splitShares,
	watchEntries
} from './overview.ts';

const entry = (over: Partial<OverviewEntry> & { id: number }): OverviewEntry => ({
	kind: 'user',
	name: 'p',
	usedBytes: 0,
	limitBytes: null,
	state: 'ok',
	...over
});
const ids = (list: OverviewEntry[]) => list.map((e) => e.id);

// The same cases as internal/quota/overview_test.go: the mock and the server rank alike.
describe('rankEntries', () => {
	const input = [
		entry({ id: 1, name: 'zoe', usedBytes: 10 }),
		entry({ id: 2, name: 'Alex', usedBytes: 50 }),
		entry({ id: 3, name: 'alex', usedBytes: 10 }),
		entry({ id: 4, name: 'idle', usedBytes: 0 }),
		entry({ id: 5, name: 'same', usedBytes: 10 }),
		entry({ id: 6, name: 'same', usedBytes: 10 })
	];

	it('ranks by size, then name ignoring case, then id, and leaves out who takes nothing', () => {
		expect(ids(rankEntries(input, 10))).toEqual([2, 3, 5, 6, 1]);
	});

	it('keeps the n largest, never a negative count', () => {
		expect(ids(rankEntries(input, 2))).toEqual([2, 3]);
		expect(rankEntries(input, 0)).toEqual([]);
		expect(rankEntries(input, -3)).toEqual([]);
		expect(rankEntries([], 10)).toEqual([]);
	});

	it('does not change its input and lists ten by default', () => {
		const before = ids(input);
		rankEntries(input);
		expect(ids(input)).toEqual(before);
		const many = Array.from({ length: 25 }, (_, i) => entry({ id: i + 1, usedBytes: i + 1 }));
		const top = rankEntries(many);
		expect(top).toHaveLength(10);
		expect([top[0].id, top[9].id]).toEqual([25, 16]);
	});
});

describe('watchEntries', () => {
	const limit = 100;
	const input = [
		entry({ id: 1, name: 'ok', usedBytes: 10, limitBytes: limit, state: 'ok' }),
		entry({ id: 2, name: 'alert95', usedBytes: 95, limitBytes: limit, state: 'alert' }),
		entry({ id: 3, name: 'alert91', usedBytes: 91, limitBytes: limit, state: 'alert' }),
		entry({
			id: 4,
			kind: 'space',
			name: 'full',
			usedBytes: 100,
			limitBytes: limit,
			state: 'full'
		}),
		entry({ id: 5, name: 'over', usedBytes: 150, limitBytes: limit, state: 'over' }),
		entry({ id: 6, name: 'nolimit', usedBytes: 1000, state: 'alert' }),
		entry({
			id: 7,
			kind: 'group',
			name: 'group',
			usedBytes: 1000,
			limitBytes: 1,
			state: 'full'
		}),
		entry({ id: 9, name: 'Full', usedBytes: 100, limitBytes: limit, state: 'full' }),
		entry({ id: 10, name: 'empty', usedBytes: 0, limitBytes: 0, state: 'full' })
	];

	it('lists 100 % and more first, then the alerts, the fullest first, a group never', () => {
		expect(ids(watchEntries(input))).toEqual([10, 5, 4, 9, 2, 3]);
		expect(watchEntries([])).toEqual([]);
	});

	it('does not change its input', () => {
		const before = ids(input);
		watchEntries(input);
		expect(ids(input)).toEqual(before);
	});
});

describe('quotaStateOf', () => {
	it('follows Effective.State of the server', () => {
		const states = [0, 89, 90, 99, 100, 120].map((used) =>
			quotaStateOf(used, 100, 90, 'block')
		);
		expect(states).toEqual(['ok', 'ok', 'alert', 'alert', 'full', 'full']);
		const warn = [0, 89, 90, 100, 101].map((used) => quotaStateOf(used, 100, 90, 'warn'));
		expect(warn).toEqual(['ok', 'ok', 'alert', 'alert', 'over']);
		expect(quotaStateOf(10 ** 12, null, 90, 'block')).toBe('ok');
	});
});

describe('entryPercent', () => {
	it('rounds down, so 99.9 % never reads 100', () => {
		expect(entryPercent({ usedBytes: 999, limitBytes: 1000 })).toBe(99);
		expect(entryPercent({ usedBytes: 120, limitBytes: 100 })).toBe(120);
		expect(entryPercent({ usedBytes: 5, limitBytes: null })).toBeNull();
		expect(entryPercent({ usedBytes: 0, limitBytes: 0 })).toBe(100);
	});
});

describe('splitShares', () => {
	it('shares what the files take, and the part of the disk they take', () => {
		const s = splitShares({
			disk: { totalBytes: 1000, usedBytes: 200, freeBytes: 700, growth30dBytes: null },
			split: { personalBytes: 100, teamBytes: 50, versionsAndTrashBytes: 50 }
		});
		expect(s).toEqual({ personal: 50, team: 25, other: 25, ofDisk: 20 });
	});

	it('is zero on an empty server and says nothing of a disk that is not measured', () => {
		const s = splitShares({
			disk: { totalBytes: 0, usedBytes: 0, freeBytes: 0, growth30dBytes: null },
			split: { personalBytes: 0, teamBytes: 0, versionsAndTrashBytes: 0 }
		});
		expect(s).toEqual({ personal: 0, team: 0, other: 0, ofDisk: null });
	});
});

describe('entryRoute and hasRefusals', () => {
	it('sends each kind to the tab that sets it', () => {
		expect(entryRoute({ kind: 'user' })).toBe('/(app)/admin/users');
		expect(entryRoute({ kind: 'group' })).toBe('/(app)/admin/groups');
		expect(entryRoute({ kind: 'space' })).toBe('/(app)/admin/spaces');
	});

	it('knows refusals only once some are counted', () => {
		expect(hasRefusals({ refused30d: { quota: 0, fileType: 0 } })).toBe(false);
		expect(hasRefusals({ refused30d: { quota: 0, fileType: 2 } })).toBe(true);
	});
});
