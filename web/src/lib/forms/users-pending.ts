import { leavesNoActiveAdmin } from '#lib/api/mock.ts';
import type {
	LinkCreationDefault,
	LinkPermissionSetting,
	UpdateUserRequest,
	User
} from '#lib/api/types.ts';

/*
 * The pending changes of the users page, as pure functions on plain data.
 * Nothing here calls the API: the page keeps a `PendingUsers`, shows it on
 * the rows, and "Save" turns it into an ordered list of steps (`planSteps`),
 * runs them one call each (`applySteps`) and drops the ones that worked
 * (`settle`). Passwords live here, in memory, and nowhere else.
 */

/** An account to create. `key` identifies it before the server gives it an id. */
export interface NewUser {
	key: string;
	username: string;
	password: string;
	isAdmin: boolean;
}

/** Every pending change. Only values that differ from the stored account are kept. */
export interface PendingUsers {
	creates: NewUser[];
	/** The wanted `isAdmin`, by user id. */
	admin: Record<number, boolean>;
	/** The wanted `disabled`, by user id. */
	disabled: Record<number, boolean>;
	/** The new password, by user id. */
	passwords: Record<number, string>;
	/** Ids of the accounts to delete. */
	deletes: number[];
	/** Ids of the accounts whose two-step sign-in to remove (lost phone and codes). */
	twoFactorOff?: number[];
	/** The wanted "Create links" setting, by user id (v0.5); only values that differ from the stored one. */
	linkPermission?: Record<number, LinkPermissionSetting>;
	/** The wanted server default of "Create links" (v0.5), when it differs from the saved one. */
	linkCreation?: LinkCreationDefault;
	/** The wanted "Everyone can export their data" (1.3), when it differs from the saved one. */
	personalExport?: boolean;
}

export function emptyPending(): PendingUsers {
	return { creates: [], admin: {}, disabled: {}, passwords: {}, deletes: [] };
}

/** How many changes are pending: each new account, role, state, password and deletion counts one. */
export function countChanges(p: PendingUsers): number {
	return (
		p.creates.length +
		Object.keys(p.admin).length +
		Object.keys(p.disabled).length +
		Object.keys(p.passwords).length +
		p.deletes.length +
		(p.twoFactorOff?.length ?? 0) +
		Object.keys(p.linkPermission ?? {}).length +
		(p.linkCreation ? 1 : 0) +
		(p.personalExport === undefined ? 0 : 1)
	);
}

/** The account as it will be once saved (role and state only; a deletion is not applied here). */
export function effectiveUser(user: User, p: PendingUsers): User {
	return {
		...user,
		isAdmin: p.admin[user.id] ?? user.isAdmin,
		disabled: p.disabled[user.id] ?? user.disabled
	};
}

/** A new account as a user, with a negative id, so the rules can count it. */
function newAsUser(created: NewUser, index: number): User {
	return {
		id: -(index + 1),
		username: created.username,
		isAdmin: created.isAdmin,
		source: 'local',
		disabled: false,
		quotaBytes: null,
		usedBytes: 0,
		createdAt: '',
		lastLoginAt: null
	};
}

/** The accounts once everything pending is applied: those to delete are gone, those to create are in. */
export function effectiveUsers(users: readonly User[], p: PendingUsers): User[] {
	return [
		...users.filter((u) => !p.deletes.includes(u.id)).map((u) => effectiveUser(u, p)),
		...p.creates.map(newAsUser)
	];
}

const without = <T>(record: Record<number, T>, id: number): Record<number, T> => {
	const copy = { ...record };
	delete copy[id];
	return copy;
};

/** Flips the role. Back to the stored value, the change disappears (it is undone). */
export function toggleAdmin(p: PendingUsers, user: User): PendingUsers {
	const wanted = !(p.admin[user.id] ?? user.isAdmin);
	return {
		...p,
		admin:
			wanted === user.isAdmin ? without(p.admin, user.id) : { ...p.admin, [user.id]: wanted }
	};
}

/** Flips enabled/disabled. Back to the stored value, the change disappears. */
export function toggleDisabled(p: PendingUsers, user: User): PendingUsers {
	const wanted = !(p.disabled[user.id] ?? user.disabled);
	return {
		...p,
		disabled:
			wanted === user.disabled
				? without(p.disabled, user.id)
				: { ...p.disabled, [user.id]: wanted }
	};
}

export function setPassword(p: PendingUsers, id: number, password: string): PendingUsers {
	return { ...p, passwords: { ...p.passwords, [id]: password } };
}

export function clearPassword(p: PendingUsers, id: number): PendingUsers {
	return { ...p, passwords: without(p.passwords, id) };
}

/**
 * Marks an account to delete, or takes the mark off. Deleting makes its other
 * changes pointless, so they are dropped with it.
 */
export function toggleDelete(p: PendingUsers, id: number): PendingUsers {
	if (p.deletes.includes(id)) return { ...p, deletes: p.deletes.filter((d) => d !== id) };
	return {
		...p,
		admin: without(p.admin, id),
		disabled: without(p.disabled, id),
		passwords: without(p.passwords, id),
		twoFactorOff: (p.twoFactorOff ?? []).filter((d) => d !== id),
		linkPermission: without(p.linkPermission ?? {}, id),
		deletes: [...p.deletes, id]
	};
}

/** Marks an account's two-step sign-in to remove, or takes the mark off. */
export function toggleTwoFactorOff(p: PendingUsers, id: number): PendingUsers {
	if (p.personalExport !== undefined) {
		steps.push({ key: personalExportKey, kind: 'settings', personalExport: p.personalExport });
	}

	const off = p.twoFactorOff ?? [];
	return {
		...p,
		twoFactorOff: off.includes(id) ? off.filter((d) => d !== id) : [...off, id]
	};
}

/** Sets a person's "Create links" setting. Back to the stored value, the change disappears. */
export function setLinkPermission(
	p: PendingUsers,
	user: User,
	wanted: LinkPermissionSetting
): PendingUsers {
	const stored = user.linkPermission?.setting ?? 'default';
	const next = without(p.linkPermission ?? {}, user.id);
	return { ...p, linkPermission: wanted === stored ? next : { ...next, [user.id]: wanted } };
}

/** Sets the server's default of "Create links". Back to the saved value, the change disappears. */
export function setLinkCreation(
	p: PendingUsers,
	wanted: LinkCreationDefault,
	saved: LinkCreationDefault
): PendingUsers {
	const next = { ...p };
	if (wanted === saved) delete next.linkCreation;
	else next.linkCreation = wanted;
	return next;
}

/** Sets the server's "Everyone can export their data". Back to the saved value, the change disappears. */
export function setPersonalExport(p: PendingUsers, wanted: boolean, saved: boolean): PendingUsers {
	const next = { ...p };
	if (wanted === saved) delete next.personalExport;
	else next.personalExport = wanted;
	return next;
}

export function addCreate(p: PendingUsers, created: NewUser): PendingUsers {
	return { ...p, creates: [...p.creates, created] };
}

export function removeCreate(p: PendingUsers, key: string): PendingUsers {
	return { ...p, creates: p.creates.filter((c) => c.key !== key) };
}

/** What the server would refuse, found in the browser first. */
export type RuleCode = 'self_action' | 'last_admin' | 'taken';

const sameName = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();

/** True when an account (stored, or pending creation other than `exceptKey`) already has this name. */
export function isNameTaken(
	users: readonly User[],
	p: PendingUsers,
	username: string,
	exceptKey?: string
): boolean {
	return (
		users.some((u) => sameName(u.username, username)) ||
		p.creates.some((c) => c.key !== exceptKey && sameName(c.username, username))
	);
}

/**
 * Why a role or state change, or a deletion, cannot be made now: it is the
 * person's own account (`self_action`), or it would leave no active
 * administrator once everything pending is applied (`last_admin`). Null when
 * it is fine. Checked against the accounts as they will be, not as they are.
 */
export function blockedAction(
	users: readonly User[],
	p: PendingUsers,
	meId: number | undefined,
	action: 'demote' | 'disable' | 'delete',
	target: User
): RuleCode | null {
	const now = effectiveUser(target, p);
	if (target.id === meId) {
		if (action === 'delete') return 'self_action';
		if (action === 'demote' && now.isAdmin) return 'self_action';
		if (action === 'disable' && !now.disabled) return 'self_action';
	}
	const concerned =
		action === 'demote' ? now.isAdmin : action === 'disable' ? !now.disabled : true;
	if (concerned && leavesNoActiveAdmin(effectiveUsers(users, p), now)) return 'last_admin';
	return null;
}

/** One API call of "Save". */
export type Step =
	| { key: string; kind: 'create'; create: NewUser }
	| { key: string; kind: 'update'; userId: number; body: UpdateUserRequest }
	| { key: string; kind: 'password'; userId: number; password: string }
	| { key: string; kind: 'delete'; userId: number }
	| {
			key: string;
			kind: 'settings';
			linkCreation?: LinkCreationDefault;
			personalExport?: boolean;
	  };

export const createKey = (key: string) => `create:${key}`;
export const updateKey = (id: number) => `update:${id}`;
export const passwordKey = (id: number) => `password:${id}`;
export const deleteKey = (id: number) => `delete:${id}`;
/** The step of the server's default of "Create links". */
export const linkCreationKey = 'settings:link-creation';
/** The step of the server's "Everyone can export their data". */
export const personalExportKey = 'settings:personal-export';

/** The step keys that concern one stored account, to show a message on its row. */
export const stepKeysOf = (id: number): string[] => [updateKey(id), passwordKey(id), deleteKey(id)];

/**
 * The calls "Save" makes, in a safe order: creations, then updates, then
 * password resets, then deletions. Within the updates, the ones that give
 * (administrator, enabled) go before the ones that take away, so that
 * "make B an administrator, remove A's rights" never passes through a moment
 * with no active administrator. A role and a state of one account go in one call.
 */
export function planSteps(users: readonly User[], p: PendingUsers): Step[] {
	const known = new Set(users.map((u) => u.id));
	const deleted = new Set(p.deletes);
	const steps: Step[] = p.creates.map((create) => ({
		key: createKey(create.key),
		kind: 'create',
		create
	}));

	if (p.linkCreation) {
		steps.push({ key: linkCreationKey, kind: 'settings', linkCreation: p.linkCreation });
	}

	if (p.personalExport !== undefined) {
		steps.push({ key: personalExportKey, kind: 'settings', personalExport: p.personalExport });
	}

	const off = p.twoFactorOff ?? [];
	const links = p.linkPermission ?? {};
	const ids = [
		...new Set(
			[
				...Object.keys(p.admin),
				...Object.keys(p.disabled),
				...Object.keys(links),
				...off
			].map(Number)
		)
	]
		.filter((id) => known.has(id) && !deleted.has(id))
		.sort((a, b) => a - b);
	const updates = ids.map((id): Extract<Step, { kind: 'update' }> => {
		const body: UpdateUserRequest = {};
		if (id in p.admin) body.isAdmin = p.admin[id];
		if (id in p.disabled) body.disabled = p.disabled[id];
		if (off.includes(id)) body.twoFactor = false;
		if (id in links) body.linkPermission = links[id];
		return { key: updateKey(id), kind: 'update', userId: id, body };
	});
	const takesAway = (step: Extract<Step, { kind: 'update' }>) =>
		step.body.isAdmin === false || step.body.disabled === true;
	steps.push(...updates.filter((s) => !takesAway(s)), ...updates.filter(takesAway));

	for (const [id, password] of Object.entries(p.passwords)) {
		if (known.has(Number(id)) && !deleted.has(Number(id))) {
			steps.push({
				key: passwordKey(Number(id)),
				kind: 'password',
				userId: Number(id),
				password
			});
		}
	}
	for (const id of p.deletes) {
		if (known.has(id)) steps.push({ key: deleteKey(id), kind: 'delete', userId: id });
	}
	return steps;
}

/**
 * The steps the browser already knows the server would refuse, by key: the
 * person's own account, a name used twice, a result with no active
 * administrator. They are not sent; their row says why.
 */
export function blockedSteps(
	users: readonly User[],
	p: PendingUsers,
	meId: number | undefined
): Record<string, RuleCode> {
	const blocked: Record<string, RuleCode> = {};
	const takesAway = (id: number, body: UpdateUserRequest) =>
		body.isAdmin === false || body.disabled === true || p.deletes.includes(id);
	const noAdminLeft = !effectiveUsers(users, p).some((u) => u.isAdmin && !u.disabled);
	for (const step of planSteps(users, p)) {
		if (step.kind === 'create') {
			const earlier = p.creates.slice(0, p.creates.indexOf(step.create));
			if (
				users.some((u) => sameName(u.username, step.create.username)) ||
				earlier.some((c) => sameName(c.username, step.create.username))
			) {
				blocked[step.key] = 'taken';
			}
		} else if (step.kind === 'update') {
			if (
				step.userId === meId &&
				(step.body.isAdmin === false || step.body.disabled === true)
			) {
				blocked[step.key] = 'self_action';
			} else if (noAdminLeft && takesAway(step.userId, step.body)) {
				blocked[step.key] = 'last_admin';
			}
		} else if (step.kind === 'delete') {
			if (step.userId === meId) blocked[step.key] = 'self_action';
			else if (noAdminLeft && users.find((u) => u.id === step.userId)?.isAdmin) {
				blocked[step.key] = 'last_admin';
			}
		}
	}
	return blocked;
}

/**
 * Which steps give administrator access and which take it away, by key. The
 * order of `planSteps` puts the first before the second so that there is
 * never a moment with no administrator; the dependency also has to hold when
 * a step fails: if the one that gives access did not go through, the one that
 * takes it away must not be sent either (see `applySteps`).
 */
export interface AdminOrdering {
	/** Creating an administrator, promoting, enabling an administrator. */
	grants: string[];
	/** Demoting, disabling or deleting an enabled administrator. */
	takes: string[];
}

export function adminOrdering(users: readonly User[], p: PendingUsers): AdminOrdering {
	const byId = new Map(users.map((u) => [u.id, u]));
	const ordering: AdminOrdering = { grants: [], takes: [] };
	for (const step of planSteps(users, p)) {
		if (step.kind === 'settings') continue;
		if (step.kind === 'create') {
			if (step.create.isAdmin) ordering.grants.push(step.key);
			continue;
		}
		const target = byId.get(step.userId);
		if (!target?.isAdmin) {
			if (step.kind === 'update' && step.body.isAdmin === true)
				ordering.grants.push(step.key);
			continue;
		}
		if (step.kind === 'update') {
			if (step.body.isAdmin === false && !target.disabled) ordering.takes.push(step.key);
			else if (step.body.disabled === true && !target.disabled) ordering.takes.push(step.key);
			else if (step.body.disabled === false && step.body.isAdmin !== false) {
				ordering.grants.push(step.key);
			}
		} else if (step.kind === 'delete' && !target.disabled) ordering.takes.push(step.key);
	}
	return ordering;
}

/** What one call came to. `stop` ends "Save" there (the session is over). */
export type StepOutcome = { ok: true } | { ok: false; message: string; stop?: boolean };

export interface ApplyResult {
	/** Keys of the steps that worked. */
	done: string[];
	/** The steps that failed, with the reason in words. */
	failed: { key: string; message: string }[];
	/** Keys of the steps never tried because "Save" stopped before them. */
	skipped: string[];
}

/**
 * Runs the steps one after the other, one call each. A failure keeps that
 * change pending and goes on with the rest; only `stop` ends the run (the
 * remaining steps are `skipped`, still pending). A step in `blocked` is not
 * run: it fails with the message given for it. With `ordering`, once a step
 * that gives access has failed, the ones that take access away are held back
 * the same way, with `heldBack` as their message.
 */
export async function applySteps(
	steps: readonly Step[],
	run: (step: Step) => Promise<StepOutcome>,
	blocked: Readonly<Record<string, string>> = {},
	ordering?: AdminOrdering & { heldBack: string }
): Promise<ApplyResult> {
	const result: ApplyResult = { done: [], failed: [], skipped: [] };
	let stopped = false;
	let grantFailed = false;
	for (const step of steps) {
		if (stopped) {
			result.skipped.push(step.key);
			continue;
		}
		if (step.key in blocked) {
			result.failed.push({ key: step.key, message: blocked[step.key] });
			if (ordering?.grants.includes(step.key)) grantFailed = true;
			continue;
		}
		if (grantFailed && ordering?.takes.includes(step.key)) {
			result.failed.push({ key: step.key, message: ordering.heldBack });
			continue;
		}
		let outcome: StepOutcome;
		try {
			outcome = await run(step);
		} catch (error) {
			outcome = {
				ok: false,
				message: error instanceof Error ? error.message : String(error)
			};
		}
		if (outcome.ok) result.done.push(step.key);
		else {
			result.failed.push({ key: step.key, message: outcome.message });
			if (ordering?.grants.includes(step.key)) grantFailed = true;
			if (outcome.stop) stopped = true;
		}
	}
	return result;
}

/** What is still pending once the steps that worked are removed. */
export function settle(
	p: PendingUsers,
	steps: readonly Step[],
	done: readonly string[]
): PendingUsers {
	const finished = new Set(done);
	let next: PendingUsers = { ...p };
	for (const step of steps) {
		if (!finished.has(step.key)) continue;
		if (step.kind === 'create')
			next.creates = next.creates.filter((c) => c.key !== step.create.key);
		else if (step.kind === 'update') {
			next = {
				...next,
				admin: without(next.admin, step.userId),
				disabled: without(next.disabled, step.userId),
				twoFactorOff: (next.twoFactorOff ?? []).filter((id) => id !== step.userId),
				linkPermission: without(next.linkPermission ?? {}, step.userId)
			};
		} else if (step.kind === 'settings') {
			next = { ...next };
			if (step.linkCreation !== undefined) delete next.linkCreation;
			if (step.personalExport !== undefined) delete next.personalExport;
		} else if (step.kind === 'password') next = clearPassword(next, step.userId);
		else next = { ...next, deletes: next.deletes.filter((id) => id !== step.userId) };
	}
	return next;
}
