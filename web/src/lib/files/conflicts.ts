import type { Space } from '#lib/api/types.ts';
import type { UploadItem } from '#lib/upload/contract.ts';
import { splitPath } from '#lib/upload/plan.ts';

/*
 * Name conflicts when uploading, as pure functions. Before the upload queue
 * gets the items, the top-level names of the drop (a file, or the top folder
 * of a dropped folder) are compared with the live names of the target folder.
 * Names are compared exactly, like the server does.
 */

/** A top-level thing the person is sending. */
export interface Incoming {
	name: string;
	isDir: boolean;
	/** Bytes of a file; for a folder, the sum of the files under it. */
	size: number;
}

/** An item of the target folder. */
export interface Existing {
	id: string;
	name: string;
	isDir: boolean;
	size: number;
	/** 1.8 (#98): the person cannot see it, only its name is known; it cannot be replaced. */
	hidden?: boolean;
}

export interface Conflict {
	incoming: Incoming;
	existing: Existing;
	/**
	 * "Replace" makes a new version of the existing file instead of trashing
	 * it (`markInPlace`): both are files and the space keeps old versions.
	 */
	inPlace?: boolean;
}

export type Choice = 'replace' | 'keep' | 'skip';

/** What the person answered for one conflict; `all` extends it to the rest of this upload. */
export interface Answer {
	choice: Choice;
	all: boolean;
}

/** The first segment of a relative path, or the file name when the path says nothing. */
function topOf(path: string, fallback: string): { name: string; nested: boolean } {
	const parts = splitPath(path);
	if (parts.length === 0) return { name: fallback, nested: false };
	return { name: parts[0], nested: parts.length > 1 };
}

/** The top-level names of a drop, in order of first appearance, one per name. */
export function topLevel(
	items: readonly UploadItem[],
	folders: readonly string[] = []
): Incoming[] {
	const found = new Map<string, Incoming>();
	const add = (name: string, isDir: boolean, size: number) => {
		const known = found.get(name);
		if (known) known.size += size;
		else found.set(name, { name, isDir, size });
	};
	for (const item of items) {
		const { name, nested } = topOf(item.relativePath, item.file.name);
		add(name, nested, item.file.size);
	}
	for (const path of folders) {
		const { name } = topOf(path, '');
		if (name) add(name, true, 0);
	}
	return [...found.values()];
}

/** The incoming names that are already used in the folder, with what uses them. */
export function findConflicts(
	incoming: readonly Incoming[],
	existing: readonly Existing[]
): Conflict[] {
	const byName = new Map(existing.map((e) => [e.name, e]));
	const conflicts: Conflict[] = [];
	for (const entry of incoming) {
		const found = byName.get(entry.name);
		if (found) conflicts.push({ incoming: entry, existing: found });
	}
	return conflicts;
}

/**
 * Whether "Replace" keeps the file and makes a new version in a space
 * (owner's decision, 2026-11-19): the space says so (`Space.history`, GET
 * /spaces), the very flag the server decides on at the end of the upload. A
 * mounted space shows its folder as it is on the disk and keeps no old
 * version: the old item goes to the trash.
 */
export function keepsVersions(space: Pick<Space, 'history'> | null | undefined): boolean {
	return space?.history === true;
}

/** Marks the conflicts whose "Replace" makes a new version: a file replacing a file, in a space that keeps versions. */
export function markInPlace(conflicts: readonly Conflict[], versions: boolean): Conflict[] {
	return conflicts.map((c) => ({
		...c,
		inPlace: versions && !c.existing.isDir && !c.incoming.isDir
	}));
}

/** What the answers make of a drop. */
export interface Resolution {
	items: UploadItem[];
	folders: string[];
	/** The existing items to send to the trash before the upload starts. */
	replaced: Existing[];
	/** The existing files that get a new version: their items carry `replaceId`. */
	versioned: Existing[];
	/** The top-level names that are skipped, with everything under them. */
	skipped: string[];
}

/**
 * Applies the answers (by incoming name): "skip" removes the item and
 * everything under it, "replace" lists the existing item to trash, or,
 * for a conflict `inPlace`, names it in the item's `replaceId`; "keep"
 * changes nothing (the server numbers the new one).
 */
export function resolve(
	items: readonly UploadItem[],
	folders: readonly string[],
	conflicts: readonly Conflict[],
	answers: ReadonlyMap<string, Choice>
): Resolution {
	const skipped = conflicts
		.filter((c) => answers.get(c.incoming.name) === 'skip')
		.map((c) => c.incoming.name);
	const replacing = conflicts.filter((c) => answers.get(c.incoming.name) === 'replace');
	const versioned = replacing.filter((c) => c.inPlace);
	const replaceIds = new Map(versioned.map((c) => [c.incoming.name, c.existing.id]));
	const skippedNames = new Set(skipped);
	return {
		items: items
			.filter((item) => !skippedNames.has(topOf(item.relativePath, item.file.name).name))
			.map((item) => {
				const { name, nested } = topOf(item.relativePath, item.file.name);
				const replaceId = nested ? undefined : replaceIds.get(name);
				return replaceId ? { ...item, replaceId } : item;
			}),
		folders: folders.filter((path) => !skippedNames.has(topOf(path, '').name)),
		replaced: replacing.filter((c) => !c.inPlace).map((c) => c.existing),
		versioned: versioned.map((c) => c.existing),
		skipped
	};
}

/**
 * Asks about each conflict, one at a time, in order. "Apply to all" on an
 * answer settles the rest without asking again. `ask` gets the conflict and
 * how many come after it. Returns the answers by incoming name.
 */
export async function collectAnswers(
	conflicts: readonly Conflict[],
	ask: (conflict: Conflict, remaining: number) => Promise<Answer>
): Promise<Map<string, Choice>> {
	const answers = new Map<string, Choice>();
	let forAll: Choice | null = null;
	for (const [index, conflict] of conflicts.entries()) {
		if (forAll) {
			answers.set(conflict.incoming.name, forAll);
			continue;
		}
		const answer = await ask(conflict, conflicts.length - index - 1);
		answers.set(conflict.incoming.name, answer.choice);
		if (answer.all) forAll = answer.choice;
	}
	return answers;
}
