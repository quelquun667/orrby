import { describe, expect, it } from 'vitest';
import type { User } from '#lib/api/types.ts';
import {
	addCreate,
	adminOrdering,
	applySteps,
	blockedAction,
	blockedSteps,
	countChanges,
	effectiveUser,
	effectiveUsers,
	emptyPending,
	isNameTaken,
	planSteps,
	removeCreate,
	setPassword,
	settle,
	toggleAdmin,
	toggleDelete,
	toggleDisabled,
	type NewUser,
	type Step
} from './users-pending.ts';

function user(id: number, name: string, extra: Partial<User> = {}): User {
	return {
		id,
		username: name,
		isAdmin: false,
		source: 'local',
		disabled: false,
		quotaBytes: null,
		usedBytes: 0,
		createdAt: '',
		lastLoginAt: null,
		...extra
	};
}

const ALEX = user(1, 'alex', { isAdmin: true });
const CAMILLE = user(2, 'camille');
const SAMI = user(3, 'sami');
const USERS = [ALEX, CAMILLE, SAMI];
const ME = 1;

const newcomer = (key: string, username: string, isAdmin = false): NewUser => ({
	key,
	username,
	password: 'orrby-demo-1234',
	isAdmin
});

describe('pending changes', () => {
	it('counts each change once', () => {
		let p = emptyPending();
		expect(countChanges(p)).toBe(0);
		p = addCreate(p, newcomer('a', 'lea'));
		p = toggleAdmin(p, CAMILLE);
		p = toggleDisabled(p, SAMI);
		p = setPassword(p, SAMI.id, 'another-password');
		p = toggleDelete(p, 99);
		expect(countChanges(p)).toBe(5);
	});

	it('undoes a role change by flipping it back', () => {
		let p = toggleAdmin(emptyPending(), CAMILLE);
		expect(effectiveUser(CAMILLE, p).isAdmin).toBe(true);
		p = toggleAdmin(p, CAMILLE);
		expect(effectiveUser(CAMILLE, p).isAdmin).toBe(false);
		expect(countChanges(p)).toBe(0);
	});

	it('undoes a state change by flipping it back', () => {
		let p = toggleDisabled(emptyPending(), SAMI);
		expect(countChanges(p)).toBe(1);
		p = toggleDisabled(p, SAMI);
		expect(countChanges(p)).toBe(0);
	});

	it('drops a creation, and the mark of a deletion can be taken off', () => {
		let p = addCreate(emptyPending(), newcomer('a', 'lea'));
		p = removeCreate(p, 'a');
		expect(p.creates).toEqual([]);
		p = toggleDelete(p, SAMI.id);
		expect(p.deletes).toEqual([SAMI.id]);
		p = toggleDelete(p, SAMI.id);
		expect(p.deletes).toEqual([]);
	});

	it('forgets the other changes of an account marked for deletion', () => {
		let p = toggleAdmin(emptyPending(), CAMILLE);
		p = setPassword(p, CAMILLE.id, 'another-password');
		p = toggleDelete(p, CAMILLE.id);
		expect(countChanges(p)).toBe(1);
		expect(p.passwords).toEqual({});
	});

	it('shows the accounts as they will be', () => {
		let p = toggleDelete(emptyPending(), SAMI.id);
		p = addCreate(p, newcomer('a', 'lea', true));
		const result = effectiveUsers(USERS, p);
		expect(result.map((u) => u.username)).toEqual(['alex', 'camille', 'lea']);
		expect(result[2].isAdmin).toBe(true);
	});
});

describe('rules checked in the browser', () => {
	it('refuses to act on the own account', () => {
		const p = emptyPending();
		expect(blockedAction(USERS, p, ME, 'demote', ALEX)).toBe('self_action');
		expect(blockedAction(USERS, p, ME, 'disable', ALEX)).toBe('self_action');
		expect(blockedAction(USERS, p, ME, 'delete', ALEX)).toBe('self_action');
		expect(blockedAction(USERS, p, ME, 'disable', CAMILLE)).toBeNull();
	});

	it('refuses to leave no active administrator, counting what is pending', () => {
		const other = user(4, 'noa', { isAdmin: true });
		const users = [ALEX, other];
		// Someone else (id 9) demotes the two administrators one after the other.
		let p = emptyPending();
		expect(blockedAction(users, p, 9, 'demote', ALEX)).toBeNull();
		p = toggleAdmin(p, ALEX);
		expect(blockedAction(users, p, 9, 'demote', other)).toBe('last_admin');
		expect(blockedAction(users, p, 9, 'delete', other)).toBe('last_admin');
		expect(blockedAction(users, p, 9, 'disable', other)).toBe('last_admin');
	});

	it('lets an administrator go once another one is pending', () => {
		const p = addCreate(emptyPending(), newcomer('a', 'lea', true));
		expect(blockedAction(USERS, p, 9, 'demote', ALEX)).toBeNull();
	});

	it('finds a name already taken among accounts and pending creations, ignoring case', () => {
		const p = addCreate(emptyPending(), newcomer('a', 'Lea'));
		expect(isNameTaken(USERS, p, 'CAMILLE')).toBe(true);
		expect(isNameTaken(USERS, p, 'lea')).toBe(true);
		expect(isNameTaken(USERS, p, 'lea', 'a')).toBe(false);
		expect(isNameTaken(USERS, p, 'zoe')).toBe(false);
	});

	it('flags at save time what the server would refuse', () => {
		let p = addCreate(emptyPending(), newcomer('a', 'camille'));
		p = addCreate(p, newcomer('b', 'zoe'));
		p = addCreate(p, newcomer('c', 'ZOE'));
		const blocked = blockedSteps(USERS, p, ME);
		expect(blocked['create:a']).toBe('taken');
		expect(blocked['create:b']).toBeUndefined();
		expect(blocked['create:c']).toBe('taken');
	});

	it('flags a step on the own account and a result with no administrator', () => {
		let p = toggleAdmin(emptyPending(), ALEX);
		expect(blockedSteps(USERS, p, ME)['update:1']).toBe('self_action');
		p = toggleDelete(emptyPending(), ALEX.id);
		expect(blockedSteps(USERS, p, 9)['delete:1']).toBe('last_admin');
	});
});

describe('planSteps', () => {
	it('orders creations, updates, password resets, then deletions', () => {
		let p = toggleDelete(emptyPending(), SAMI.id);
		p = setPassword(p, CAMILLE.id, 'another-password');
		p = toggleAdmin(p, CAMILLE);
		p = addCreate(p, newcomer('a', 'lea'));
		expect(planSteps(USERS, p).map((s) => s.key)).toEqual([
			'create:a',
			'update:2',
			'password:2',
			'delete:3'
		]);
	});

	it('gives rights before it takes them away', () => {
		// alex (admin) is demoted and camille promoted: camille must come first.
		let p = toggleAdmin(emptyPending(), ALEX);
		p = toggleAdmin(p, CAMILLE);
		expect(planSteps(USERS, p).map((s) => s.key)).toEqual(['update:2', 'update:1']);
	});

	it('puts a role and a state of one account in one call', () => {
		let p = toggleAdmin(emptyPending(), CAMILLE);
		p = toggleDisabled(p, CAMILLE);
		const steps = planSteps(USERS, p);
		expect(steps).toHaveLength(1);
		expect(steps[0]).toMatchObject({ kind: 'update', body: { isAdmin: true, disabled: true } });
	});

	it('skips accounts the list does not know any more', () => {
		const p = toggleAdmin(emptyPending(), user(42, 'ghost'));
		expect(planSteps(USERS, p)).toEqual([]);
	});
});

describe('applySteps', () => {
	it('runs every step in order, one call each', async () => {
		let p = toggleAdmin(emptyPending(), CAMILLE);
		p = toggleDelete(p, SAMI.id);
		const calls: string[] = [];
		const result = await applySteps(planSteps(USERS, p), async (step) => {
			calls.push(step.key);
			return { ok: true };
		});
		expect(calls).toEqual(['update:2', 'delete:3']);
		expect(result).toEqual({ done: ['update:2', 'delete:3'], failed: [], skipped: [] });
	});

	it('keeps the failed ones and applies the rest', async () => {
		let p = toggleAdmin(emptyPending(), CAMILLE);
		p = setPassword(p, SAMI.id, 'another-password');
		p = toggleDelete(p, 99);
		const steps = planSteps([...USERS, user(99, 'old')], p);
		const result = await applySteps(steps, async (step) =>
			step.key === 'password:3' ? { ok: false, message: 'refused' } : { ok: true }
		);
		expect(result.failed).toEqual([{ key: 'password:3', message: 'refused' }]);
		expect(result.done).toEqual(['update:2', 'delete:99']);
		const left = settle(p, steps, result.done);
		expect(left.passwords).toEqual({ 3: 'another-password' });
		expect(countChanges(left)).toBe(1);
	});

	it('does not send a blocked step and says why', async () => {
		const p = addCreate(emptyPending(), newcomer('a', 'camille'));
		const steps = planSteps(USERS, p);
		const sent: Step[] = [];
		const result = await applySteps(
			steps,
			async (step) => {
				sent.push(step);
				return { ok: true };
			},
			{ 'create:a': 'Name used' }
		);
		expect(sent).toEqual([]);
		expect(result.failed).toEqual([{ key: 'create:a', message: 'Name used' }]);
	});

	it('stops at an expired session and leaves the rest pending', async () => {
		let p = toggleAdmin(emptyPending(), CAMILLE);
		p = toggleDelete(p, SAMI.id);
		const steps = planSteps(USERS, p);
		const result = await applySteps(steps, async () => ({
			ok: false,
			message: '',
			stop: true
		}));
		expect(result.failed).toHaveLength(1);
		expect(result.skipped).toEqual(['delete:3']);
		expect(countChanges(settle(p, steps, result.done))).toBe(2);
	});

	it('turns a thrown error into a failure and goes on', async () => {
		const p = toggleAdmin(toggleAdmin(emptyPending(), CAMILLE), SAMI);
		const result = await applySteps(planSteps(USERS, p), async (step) => {
			if (step.key === 'update:2') throw new Error('boom');
			return { ok: true };
		});
		expect(result.failed).toEqual([{ key: 'update:2', message: 'boom' }]);
		expect(result.done).toEqual(['update:3']);
	});
});

describe('admin ordering', () => {
	const BOB = user(4, 'bob', { isAdmin: true });
	const HELD = 'held back';
	const ordering = (users: User[], p: ReturnType<typeof emptyPending>) => ({
		...adminOrdering(users, p),
		heldBack: HELD
	});

	it('tells the steps that give access from the ones that take it away', () => {
		let p = addCreate(emptyPending(), newcomer('n', 'newadmin', true));
		p = toggleAdmin(p, CAMILLE);
		p = toggleAdmin(p, BOB);
		p = toggleDisabled(p, ALEX);
		p = toggleDelete(p, SAMI.id);
		expect(adminOrdering([...USERS, BOB], p)).toEqual({
			grants: ['create:n', 'update:2'],
			takes: ['update:1', 'update:4']
		});
	});

	it('does not count a non administrator or a deleted account that is not one', () => {
		const p = toggleDelete(toggleDisabled(emptyPending(), SAMI), CAMILLE.id);
		expect(adminOrdering(USERS, p)).toEqual({ grants: [], takes: [] });
	});

	it('holds back what takes access away when a step that gives it failed', async () => {
		// Alex hands over to Camille: promote her, then demote himself.
		let p = toggleAdmin(emptyPending(), CAMILLE);
		p = toggleAdmin(p, BOB);
		const users = [...USERS, BOB];
		const sent: string[] = [];
		const result = await applySteps(
			planSteps(users, p),
			async (step) => {
				sent.push(step.key);
				return step.key === 'update:2' ? { ok: false, message: 'refused' } : { ok: true };
			},
			{},
			ordering(users, p)
		);
		expect(sent).toEqual(['update:2']);
		expect(result.failed).toEqual([
			{ key: 'update:2', message: 'refused' },
			{ key: 'update:4', message: HELD }
		]);
		expect(result.done).toEqual([]);
	});

	it('holds back too when the step that gives access was blocked', async () => {
		let p = addCreate(emptyPending(), newcomer('n', 'camille', true));
		p = toggleDelete(p, BOB.id);
		const users = [...USERS, BOB];
		const sent: string[] = [];
		const result = await applySteps(
			planSteps(users, p),
			async (step) => {
				sent.push(step.key);
				return { ok: true };
			},
			{ 'create:n': 'Name used' },
			ordering(users, p)
		);
		expect(sent).toEqual([]);
		expect(result.failed.map((f) => f.key)).toEqual(['create:n', 'delete:4']);
	});

	it('goes on with the steps that take access away when every grant worked', async () => {
		let p = toggleAdmin(emptyPending(), CAMILLE);
		p = toggleAdmin(p, BOB);
		const users = [...USERS, BOB];
		const result = await applySteps(
			planSteps(users, p),
			async () => ({ ok: true }),
			{},
			ordering(users, p)
		);
		expect(result.done).toEqual(['update:2', 'update:4']);
	});

	it('does not hold back unrelated steps', async () => {
		let p = toggleAdmin(emptyPending(), CAMILLE);
		p = setPassword(p, SAMI.id, 'another-password');
		const result = await applySteps(
			planSteps(USERS, p),
			async (step) =>
				step.key === 'update:2' ? { ok: false, message: 'refused' } : { ok: true },
			{},
			ordering(USERS, p)
		);
		expect(result.done).toEqual(['password:3']);
	});
});

describe('settle', () => {
	it('removes the creations and updates that worked', () => {
		let p = addCreate(emptyPending(), newcomer('a', 'lea'));
		p = toggleAdmin(toggleDisabled(p, CAMILLE), CAMILLE);
		const steps = planSteps(USERS, p);
		const left = settle(p, steps, ['create:a', 'update:2']);
		expect(countChanges(left)).toBe(0);
	});
});
