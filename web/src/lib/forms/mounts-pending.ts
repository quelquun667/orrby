import type {
	AddMountRequest,
	AdminMount,
	FieldCode,
	Mount,
	MountAccess,
	UpdateMountRequest
} from '#lib/api/types.ts';
import { capAccess, folderName, mountNameCode, sameAccess } from '#lib/storage/mounts.ts';

/*
 * The pending changes of the mounted spaces in Administration > Storage, as
 * pure functions on plain data. Nothing here calls the API: the page keeps a
 * `PendingMounts`, shows it on the rows, and "Save" turns it into an ordered
 * list of steps (`planSteps`), runs them one call each (`applySteps`) and
 * drops the ones that worked (`settle`).
 */

/** A space to add. `key` identifies it before the server gives it an id. */
export interface NewMount {
	key: string;
	path: string;
	name: string;
	readOnly: boolean;
	showHidden: boolean;
	access: MountAccess[];
}

/** The settings of a stored space the person changed; only values that differ are kept. */
export interface MountEdit {
	name?: string;
	readOnly?: boolean;
	showHidden?: boolean;
	access?: MountAccess[];
}

export interface PendingMounts {
	creates: NewMount[];
	/** By space id. */
	edits: Record<number, MountEdit>;
	/** A rescan to start, by space id; `confirmEmpty` says the empty folder is meant. */
	rescans: Record<number, { confirmEmpty: boolean }>;
	/** Spaces to remove, by space id, with the name the person typed to confirm. */
	removes: Record<number, string>;
}

export const emptyPending = (): PendingMounts => ({
	creates: [],
	edits: {},
	rescans: {},
	removes: {}
});

/** Each new space, edited space, rescan and removal counts one. */
export function countChanges(p: PendingMounts): number {
	return (
		p.creates.length +
		Object.keys(p.edits).length +
		Object.keys(p.rescans).length +
		Object.keys(p.removes).length
	);
}

const without = <T>(record: Record<number, T>, id: number): Record<number, T> => {
	const copy = { ...record };
	delete copy[id];
	return copy;
};

/** The space as it will be once saved (settings only). */
export function effectiveMount(mount: AdminMount, p: PendingMounts): AdminMount {
	const edit = p.edits[mount.id];
	return edit ? { ...mount, ...edit } : mount;
}

/**
 * Sets some settings of a stored space. A value back to the stored one is no
 * change, and a space with nothing left to change has no edit (it is undone).
 * Making a space read-only drops the `write` levels, which it cannot give.
 */
export function setEdit(p: PendingMounts, mount: AdminMount, patch: MountEdit): PendingMounts {
	const next: MountEdit = { ...p.edits[mount.id], ...patch };
	if (next.readOnly === true && next.access === undefined) {
		const downgraded = capAccess(mount.access);
		if (!sameAccess(downgraded, mount.access)) next.access = downgraded;
	} else if (next.readOnly === true && next.access) {
		next.access = capAccess(next.access);
	}
	if (next.name !== undefined && next.name.trim() === mount.name) delete next.name;
	if (next.readOnly === mount.readOnly) delete next.readOnly;
	if (next.showHidden === mount.showHidden) delete next.showHidden;
	if (next.access && sameAccess(next.access, mount.access)) delete next.access;
	if (next.name !== undefined) next.name = next.name.trim();
	if (Object.keys(next).length === 0) return { ...p, edits: without(p.edits, mount.id) };
	return { ...p, edits: { ...p.edits, [mount.id]: next } };
}

export function addCreate(p: PendingMounts, created: NewMount): PendingMounts {
	return { ...p, creates: [...p.creates, created] };
}

export function replaceCreate(p: PendingMounts, created: NewMount): PendingMounts {
	return { ...p, creates: p.creates.map((c) => (c.key === created.key ? created : c)) };
}

export function removeCreate(p: PendingMounts, key: string): PendingMounts {
	return { ...p, creates: p.creates.filter((c) => c.key !== key) };
}

/** Marks a space to remove (the name was typed in the dialog). Its other changes are pointless and go. */
export function markRemove(p: PendingMounts, id: number, typedName: string): PendingMounts {
	return {
		...p,
		edits: without(p.edits, id),
		rescans: without(p.rescans, id),
		removes: { ...p.removes, [id]: typedName }
	};
}

export function unmarkRemove(p: PendingMounts, id: number): PendingMounts {
	return { ...p, removes: without(p.removes, id) };
}

export function markRescan(p: PendingMounts, id: number, confirmEmpty: boolean): PendingMounts {
	if (id in p.removes) return p;
	return { ...p, rescans: { ...p.rescans, [id]: { confirmEmpty } } };
}

export function clearRescan(p: PendingMounts, id: number): PendingMounts {
	return { ...p, rescans: without(p.rescans, id) };
}

/** Everything pending about one stored space is dropped (the row's own "Undo"). */
export function clearAbout(p: PendingMounts, id: number): PendingMounts {
	return {
		...p,
		edits: without(p.edits, id),
		rescans: without(p.rescans, id),
		removes: without(p.removes, id)
	};
}

/** What is wrong with a space to add, found in the browser first. */
export interface NewMountErrors {
	path?: FieldCode;
	name?: FieldCode;
}

/**
 * Checks a space to add against the folders found, the spaces already there
 * (minus those pending removal) and the other spaces pending creation. The
 * empty form fails on `path`: nothing is added until a folder is chosen.
 */
export function validateNew(
	draft: Pick<NewMount, 'key' | 'path' | 'name'>,
	mounts: readonly AdminMount[],
	folders: readonly Mount[],
	p: PendingMounts
): NewMountErrors {
	const errors: NewMountErrors = {};
	const kept = mounts.filter((mount) => !(mount.id in p.removes));
	const others = p.creates.filter((c) => c.key !== draft.key);
	const folder = folders.find((item) => item.path === draft.path);
	if (draft.path === '') errors.path = 'required';
	else if (!folder) errors.path = 'missing';
	else if (folder.problem) errors.path = folder.problem;
	else if (
		kept.some((mount) => mount.path === draft.path) ||
		others.some((c) => c.path === draft.path)
	) {
		errors.path = 'taken';
	}
	// A folder that cannot be used says so alone: its default name would only repeat it.
	if (!errors.path) {
		const name = draft.name.trim() === '' ? folderName(draft.path) : draft.name;
		const code = mountNameCode(name, [
			...kept.map((mount) => effectiveMount(mount, p).name),
			...others.map((c) => (c.name.trim() === '' ? folderName(c.path) : c.name))
		]);
		if (code) errors.name = code;
	}
	return errors;
}

/** The name a new space will get: the typed one, or the folder's. */
export const nameOfNew = (created: Pick<NewMount, 'path' | 'name'>): string =>
	created.name.trim() === '' ? folderName(created.path) : created.name.trim();

/** Why a stored space's new name is refused, among the other spaces as they will be. */
export function validateEdit(
	mount: AdminMount,
	name: string,
	mounts: readonly AdminMount[],
	p: PendingMounts
): FieldCode | null {
	const others = [
		...mounts
			.filter((m) => m.id !== mount.id && !(m.id in p.removes))
			.map((m) => effectiveMount(m, p).name),
		...p.creates.map(nameOfNew)
	];
	return mountNameCode(name, others);
}

/** One API call of "Save". */
export type Step =
	| { key: string; kind: 'remove'; id: number; confirm: string }
	| { key: string; kind: 'update'; id: number; body: UpdateMountRequest }
	| { key: string; kind: 'rescan'; id: number; confirmEmpty: boolean }
	| { key: string; kind: 'create'; create: NewMount; body: AddMountRequest };

export const createKey = (key: string) => `create:${key}`;
export const updateKey = (id: number) => `update:${id}`;
export const rescanKey = (id: number) => `rescan:${id}`;
export const removeKey = (id: number) => `remove:${id}`;

/** The step keys that concern one stored space, to show a message on its row. */
export const stepKeysOf = (id: number): string[] => [updateKey(id), rescanKey(id), removeKey(id)];

/** The request that adds a space. */
export function addRequest(created: NewMount): AddMountRequest {
	return {
		path: created.path,
		name: created.name.trim(),
		readOnly: created.readOnly,
		showHidden: created.showHidden,
		access: created.readOnly ? capAccess(created.access) : created.access
	};
}

/**
 * The calls "Save" makes, in an order that cannot trip over itself: removals
 * (they free a folder and a name), then updates (a name given up here may be
 * taken below), then rescans (after the settings they depend on), then
 * additions. Only the spaces the page still knows are touched.
 */
export function planSteps(mounts: readonly AdminMount[], p: PendingMounts): Step[] {
	const known = new Set(mounts.map((mount) => mount.id));
	const steps: Step[] = [];
	for (const [id, confirm] of Object.entries(p.removes)) {
		if (known.has(Number(id))) {
			steps.push({ key: removeKey(Number(id)), kind: 'remove', id: Number(id), confirm });
		}
	}
	for (const [id, edit] of Object.entries(p.edits)) {
		if (!known.has(Number(id)) || Number(id) in p.removes) continue;
		const body: UpdateMountRequest = {};
		if (edit.name !== undefined) body.name = edit.name;
		if (edit.readOnly !== undefined) body.readOnly = edit.readOnly;
		if (edit.showHidden !== undefined) body.showHidden = edit.showHidden;
		if (edit.access !== undefined) body.access = edit.access;
		steps.push({ key: updateKey(Number(id)), kind: 'update', id: Number(id), body });
	}
	for (const [id, rescan] of Object.entries(p.rescans)) {
		if (known.has(Number(id)) && !(Number(id) in p.removes)) {
			steps.push({
				key: rescanKey(Number(id)),
				kind: 'rescan',
				id: Number(id),
				confirmEmpty: rescan.confirmEmpty
			});
		}
	}
	for (const create of p.creates) {
		steps.push({
			key: createKey(create.key),
			kind: 'create',
			create,
			body: addRequest(create)
		});
	}
	return steps;
}

/**
 * The steps the browser already knows the server would refuse, by key: a
 * space to add whose folder or name does not work, a rename onto another
 * name. They are not sent; their row says why.
 */
export function blockedSteps(
	mounts: readonly AdminMount[],
	folders: readonly Mount[],
	p: PendingMounts
): Record<string, NewMountErrors> {
	const blocked: Record<string, NewMountErrors> = {};
	for (const create of p.creates) {
		const errors = validateNew(create, mounts, folders, p);
		if (errors.path || errors.name) blocked[createKey(create.key)] = errors;
	}
	for (const [id, edit] of Object.entries(p.edits)) {
		const mount = mounts.find((m) => m.id === Number(id));
		if (!mount || edit.name === undefined) continue;
		const code = validateEdit(mount, edit.name, mounts, p);
		if (code) blocked[updateKey(Number(id))] = { name: code };
	}
	return blocked;
}

/** What one "Save" came to. */
export interface ApplyResult {
	done: string[];
	failed: { key: string; error: unknown }[];
}

/**
 * Runs the steps one after the other. A step that fails stays pending; the
 * next ones still run, except those about the same space (a rescan after a
 * failed update would act on settings the person did not get). A `stop`
 * predicate ends the run (the session is over).
 */
export async function applySteps(
	steps: readonly Step[],
	run: (step: Step) => Promise<void>,
	stop: (error: unknown) => boolean = () => false
): Promise<ApplyResult> {
	const result: ApplyResult = { done: [], failed: [] };
	const failedSpaces = new Set<number>();
	for (const step of steps) {
		if (step.kind !== 'create' && failedSpaces.has(step.id)) continue;
		try {
			await run(step);
			result.done.push(step.key);
		} catch (error) {
			result.failed.push({ key: step.key, error });
			if (step.kind !== 'create') failedSpaces.add(step.id);
			if (stop(error)) break;
		}
	}
	return result;
}

/** Drops what worked from the pending changes. */
export function settle(p: PendingMounts, done: readonly string[]): PendingMounts {
	const ok = new Set(done);
	return {
		creates: p.creates.filter((c) => !ok.has(createKey(c.key))),
		edits: Object.fromEntries(
			Object.entries(p.edits).filter(([id]) => !ok.has(updateKey(Number(id))))
		),
		rescans: Object.fromEntries(
			Object.entries(p.rescans).filter(([id]) => !ok.has(rescanKey(Number(id))))
		),
		removes: Object.fromEntries(
			Object.entries(p.removes).filter(([id]) => !ok.has(removeKey(Number(id))))
		)
	};
}
