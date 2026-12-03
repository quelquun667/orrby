import { afterEach, describe, expect, it } from 'vitest';
import type { AddedAddon } from '#lib/api/types.ts';
import { badgeOf, badges, clearBadges, refreshBadges } from './badges.svelte.ts';
import { useFrontends, type AddonFrontend } from './registry.ts';

const added = (id: string, state: AddedAddon['state'] = 'added') =>
	({ id, state, menu: [] }) as unknown as AddedAddon;

function frontend(id: string, load: () => Promise<number>): AddonFrontend {
	return {
		id,
		screen: async () => ({ default: (() => {}) as never }),
		menuLabels: {},
		badge: { load, label: (count) => `${count} overdue` }
	};
}

let restore = () => {};
afterEach(() => {
	restore();
	for (const k of Object.keys(badges.counts)) delete badges.counts[k];
});

describe('the counts of the sidebar entries', () => {
	it('come from the addons that give one, while they are added', async () => {
		restore = useFrontends([
			frontend('reminders', async () => 3),
			frontend('other', async () => 7)
		]);
		await refreshBadges([added('reminders'), added('other', 'error')], true);
		expect(badgeOf('reminders')).toEqual({ count: 3, label: '3 overdue' });
		expect(badgeOf('other')).toBeUndefined();
	});

	it('show nothing for zero, and keep the last count when the server fails', async () => {
		let answer: () => Promise<number> = async () => 0;
		restore = useFrontends([frontend('reminders', () => answer())]);
		await refreshBadges([added('reminders')], true);
		expect(badgeOf('reminders')).toBeUndefined();
		answer = async () => 2;
		await refreshBadges([added('reminders')], true);
		answer = async () => {
			throw new Error('offline');
		};
		await refreshBadges([added('reminders')], true);
		expect(badgeOf('reminders')?.count).toBe(2);
	});

	it('are not asked again within 5 seconds unless forced', async () => {
		let calls = 0;
		restore = useFrontends([frontend('reminders', async () => ++calls)]);
		await refreshBadges([added('reminders')], true);
		await refreshBadges([added('reminders')]);
		expect(calls).toBe(1);
	});
});

describe('clearing the counts', () => {
	it('empties them and lets a read in flight finish without bringing them back', async () => {
		let answer: (n: number) => void = () => {};
		restore = useFrontends([
			frontend('reminders', () => new Promise<number>((resolve) => (answer = resolve)))
		]);
		const read = refreshBadges([added('reminders')], true);
		clearBadges();
		answer(5);
		await read;
		expect(badgeOf('reminders')).toBeUndefined();
		badges.counts['reminders'] = 2;
		clearBadges();
		expect(badges.counts).toEqual({});
	});
});
