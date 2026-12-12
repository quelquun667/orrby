import { describe, expect, it } from 'vitest';
import { nextDue } from './mock.ts';
import type { Reminder } from './types';
import { defaultDue, endOfDay, groupByDay, isOverdue, localDate } from './view.ts';

/* The times are built on the local clock, so the tests pass in any time zone. */
const now = new Date(2026, 10, 19, 11, 0);

function reminder(id: string, due: Date | null, done = false): Reminder {
	return {
		id,
		title: id,
		due: null,
		dueAt: due ? due.toISOString() : null,
		repeat: 'none',
		done,
		doneAt: null,
		listId: 'l1',
		level: 'owner',
		created: now.toISOString(),
		updated: now.toISOString()
	};
}

describe('the day of the person', () => {
	it('ends at the next local midnight', () => {
		expect(endOfDay(now)).toBe(new Date(2026, 10, 20).toISOString());
		expect(endOfDay(new Date(2026, 11, 31, 23, 59))).toBe(new Date(2027, 0, 1).toISOString());
	});

	it('starts a new reminder tomorrow at 9:00 in the browser zone', () => {
		const due = defaultDue(now);
		expect(due).toMatchObject({ date: '2026-11-20', time: '09:00' });
		expect(due.tz.length).toBeGreaterThan(0);
		expect(localDate(new Date(2028, 1, 29))).toBe('2028-02-29');
	});
});

describe('overdue', () => {
	it('is due now or before, and not done', () => {
		expect(isOverdue(reminder('a', new Date(2026, 10, 19, 11, 0)), now)).toBe(true);
		expect(isOverdue(reminder('b', new Date(2026, 10, 19, 11, 1)), now)).toBe(false);
		expect(isOverdue(reminder('c', new Date(2026, 10, 1), true), now)).toBe(false);
		expect(isOverdue(reminder('d', null), now)).toBe(false);
	});
});

describe('groups by day', () => {
	it('puts overdue first, then today, tomorrow, each later day, no date, done', () => {
		const list = [
			reminder('later2', new Date(2026, 10, 30, 9)),
			reminder('nodate', null),
			reminder('tomorrow', new Date(2026, 10, 20, 8)),
			reminder('today', new Date(2026, 10, 19, 20)),
			reminder('later1', new Date(2026, 10, 25, 9)),
			reminder('late', new Date(2026, 10, 18, 9)),
			reminder('lateToday', new Date(2026, 10, 19, 8)),
			reminder('done', new Date(2026, 10, 1), true),
			reminder('later1b', new Date(2026, 10, 25, 18))
		];
		const groups = groupByDay(list, now);
		expect(groups.map((g) => [g.key, g.date ?? '', g.items.map((r) => r.id)])).toEqual([
			['overdue', '', ['late', 'lateToday']],
			['today', '', ['today']],
			['tomorrow', '', ['tomorrow']],
			['later', '2026-11-25', ['later1', 'later1b']],
			['later', '2026-11-30', ['later2']],
			['nodate', '', ['nodate']],
			['done', '', ['done']]
		]);
	});

	it('leaves out the empty groups', () => {
		expect(groupByDay([], now)).toEqual([]);
	});
});

describe('the next date of the in-memory API', () => {
	it('keeps the day of a monthly series through short months', () => {
		const due = { date: '2026-01-31', time: '09:00', tz: 'UTC' };
		const feb = nextDue(due, 'monthly', 31);
		expect(feb.date).toBe('2026-02-28');
		expect(nextDue(feb, 'monthly', 31).date).toBe('2026-03-31');
		expect(nextDue({ ...due, date: '2028-02-29' }, 'yearly', 29).date).toBe('2029-02-28');
		expect(nextDue({ ...due, date: '2026-12-31' }, 'daily', 31).date).toBe('2027-01-01');
	});
});
