import { restoreRequest, type Api, type RestorePlan, type RestoreTarget } from './contract.ts';

export type { RestoreTarget };

export type RestoreApi = Pick<Api, 'restoreToDate'>;

const request = restoreRequest;

/** The rehearsal: what the restore would change; nothing changes. */
export async function rehearse(
	api: RestoreApi,
	target: RestoreTarget,
	at: number
): Promise<RestorePlan> {
	return (await api.restoreToDate(request(target, at, true))).plan;
}

/** Whether a plan changes nothing at all. */
export function isEmptyPlan(plan: RestorePlan): boolean {
	return (
		plan.restored + plan.changed + plan.moved + plan.trashed + plan.broughtBack === 0 &&
		plan.skipped.length === 0
	);
}

/** Whether applying a plan would change something (skipped items alone change nothing). */
export function changesAnything(plan: RestorePlan): boolean {
	return plan.restored + plan.changed + plan.moved + plan.trashed + plan.broughtBack > 0;
}

/** The counts of a plan that are not zero, in the order the confirmation lists them. */
export function planLines(plan: RestorePlan): {
	key: 'restored' | 'changed' | 'moved' | 'broughtBack' | 'trashed' | 'skipped';
	count: number;
}[] {
	const lines = [
		{ key: 'restored', count: plan.restored },
		{ key: 'changed', count: plan.changed },
		{ key: 'moved', count: plan.moved },
		{ key: 'broughtBack', count: plan.broughtBack },
		{ key: 'trashed', count: plan.trashed },
		{ key: 'skipped', count: plan.skipped.length }
	] as const;
	return lines.filter((line) => line.count > 0).map((line) => ({ ...line }));
}

/** The instant that undoes a change made at `at` (the one just before it); null when there is none to go back to. */
export function undoInstant(at: number | null | undefined): number | null {
	return at === null || at === undefined || at < 2 ? null : at - 1;
}

/**
 * What a restore did, for the screen that follows it: "Undo" restores
 * `undoTarget` to `undoAt` (both null when the server offers no Undo: the
 * caller may not restore that folder, or nothing changed), and `remaining`
 * above 0 is "Restore incomplete: run it again".
 */
export interface RestoreOutcome {
	undoAt: number | null;
	undoTarget: RestoreTarget | null;
	remaining: number;
}

/**
 * Applies the restore the rehearsal showed: the plan's fingerprint goes back
 * as `expect`, so a tree that changed since is refused (409 `plan_changed`,
 * nothing changed). The change is recorded by the history too: the answer
 * names what "Undo" restores (`undo`, which may be a folder above the
 * target when items came back from other folders) and the instant to go
 * back to.
 */
export async function applyRestore(
	api: RestoreApi,
	target: RestoreTarget,
	at: number,
	plan: RestorePlan
): Promise<RestoreOutcome> {
	const done = await api.restoreToDate(request(target, at, false, plan.fingerprint));
	const undoAt = done.undo === undefined ? null : undoInstant(done.at);
	return {
		undoAt,
		undoTarget: undoAt === null ? null : (done.undo ?? null),
		remaining: done.remaining ?? 0
	};
}

/** Undoes a restore: the same restore, to the instant just before it (a rehearsal first, as the server asks for its fingerprint). */
export async function undoRestore(
	api: RestoreApi,
	target: RestoreTarget,
	undoAt: number
): Promise<void> {
	const plan = await rehearse(api, target, undoAt);
	if (changesAnything(plan)) await applyRestore(api, target, undoAt, plan);
}
