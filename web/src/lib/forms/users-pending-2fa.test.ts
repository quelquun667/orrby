import { describe, expect, it } from 'vitest';
import type { User } from '#lib/api/types.ts';
import {
	countChanges,
	emptyPending,
	planSteps,
	settle,
	toggleDelete,
	toggleTwoFactorOff,
	updateKey
} from './users-pending.ts';

/* Removing someone's two-step sign-in waits for "Save", like every change of the page. */

const user = (id: number): User => ({
	id,
	username: `user${id}`,
	isAdmin: false,
	source: 'local',
	disabled: false,
	quotaBytes: null,
	usedBytes: 0,
	createdAt: '',
	lastLoginAt: null,
	twoFactor: true
});

describe('two-step sign-in removal', () => {
	it('is one pending change, sent in the update of the account', () => {
		const users = [user(1), user(2)];
		const p = toggleTwoFactorOff(emptyPending(), 2);
		expect(countChanges(p)).toBe(1);
		expect(planSteps(users, p)).toEqual([
			{ key: updateKey(2), kind: 'update', userId: 2, body: { twoFactor: false } }
		]);
	});

	it('goes with the role in one call, and toggles back', () => {
		const users = [user(2)];
		let p = toggleTwoFactorOff(emptyPending(), 2);
		p = { ...p, admin: { 2: true } };
		expect(planSteps(users, p)[0]).toMatchObject({ body: { isAdmin: true, twoFactor: false } });
		expect(countChanges(toggleTwoFactorOff(p, 2))).toBe(1);
	});

	it('is dropped when the account is deleted', () => {
		const p = toggleDelete(toggleTwoFactorOff(emptyPending(), 2), 2);
		expect(p.twoFactorOff).toEqual([]);
		expect(planSteps([user(2)], p).map((s) => s.kind)).toEqual(['delete']);
	});

	it('is settled once the update worked, and kept when it failed', () => {
		const users = [user(2), user(3)];
		let p = toggleTwoFactorOff(toggleTwoFactorOff(emptyPending(), 2), 3);
		const steps = planSteps(users, p);
		p = settle(p, steps, [updateKey(2)]);
		expect(p.twoFactorOff).toEqual([3]);
		expect(countChanges(p)).toBe(1);
		expect(countChanges(settle(p, steps, [updateKey(3)]))).toBe(0);
	});
});
