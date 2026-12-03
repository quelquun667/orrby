import { describe, expect, it, vi } from 'vitest';
import type { User } from '#lib/api/types.ts';
import { updateKey, type Step } from '#lib/forms/users-pending.ts';
import {
	discardSections,
	sectionsCount,
	settleSections,
	updatedUserIds,
	withSectionSteps,
	type UserSection
} from './user-sections.ts';

const user = (id: number) => ({ id, username: `u${id}` }) as User;
const users = [user(1), user(2), user(3)];

function section(count: number, patches: Record<number, object>): UserSection {
	return {
		count,
		patchFor: (id) => patches[id],
		settle: vi.fn(),
		discard: vi.fn()
	};
}

describe('the sections of the Users page (v0.6)', () => {
	it('adds the count of every section, and nothing without one', () => {
		expect(sectionsCount({})).toBe(0);
		expect(sectionsCount({ groups: section(2, {}), quota: section(1, {}) })).toBe(3);
	});

	it("merges a section's change into the person's update step", () => {
		const steps: Step[] = [
			{ key: updateKey(1), kind: 'update', userId: 1, body: { isAdmin: true } }
		];
		const out = withSectionSteps(steps, users, {
			groups: section(1, { 1: { groupIds: [4] } })
		});
		expect(out).toEqual([
			{ key: updateKey(1), kind: 'update', userId: 1, body: { isAdmin: true, groupIds: [4] } }
		]);
	});

	it('adds an update step for a person the page did not change, after the others', () => {
		const steps: Step[] = [{ key: 'delete:3', kind: 'delete', userId: 3 }];
		const quota = { bytes: 5, unlimited: false, alertPercent: null, fullMode: null };
		const out = withSectionSteps(steps, users, {
			groups: section(1, { 2: { groupIds: [] } }),
			quota: section(1, { 2: { quota } })
		});
		expect(out).toEqual([
			steps[0],
			{ key: updateKey(2), kind: 'update', userId: 2, body: { groupIds: [], quota } }
		]);
	});

	it('sends nothing for a person being deleted', () => {
		const steps: Step[] = [{ key: 'delete:3', kind: 'delete', userId: 3 }];
		const out = withSectionSteps(steps, users, {
			groups: section(1, { 3: { groupIds: [1] } })
		});
		expect(out).toEqual(steps);
	});

	it('tells the sections who was saved, and drops their changes on discard', () => {
		const steps: Step[] = [
			{ key: updateKey(1), kind: 'update', userId: 1, body: {} },
			{ key: updateKey(2), kind: 'update', userId: 2, body: {} }
		];
		const done = updatedUserIds(steps, [updateKey(2)]);
		expect(done).toEqual([2]);
		const groups = section(1, {});
		settleSections({ groups }, done);
		expect(groups.settle).toHaveBeenCalledWith([2]);
		discardSections({ groups });
		expect(groups.discard).toHaveBeenCalledOnce();
	});
});
