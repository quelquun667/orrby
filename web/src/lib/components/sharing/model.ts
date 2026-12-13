/*
 * The draft of a calendar's or a list's sharing, in the dialog that edits it
 * (ShareAccessDialog). Pure: nothing here talks to the server. The dialog
 * keeps what the server last said (`saved`) and what the person is changing
 * (`draft`); only "Save" sends the draft, and `dirty` says whether there is
 * anything to send.
 */
import {
	MAX_SHARE_ENTRIES,
	type PrincipalKind,
	type ShareEntry,
	type ShareEntryView,
	type ShareLevel,
	type SharesPreview,
	type SharesRequest,
	type SharesResponse
} from '../../addons/shared/sharing';

/** What the dialog needs of a calendar or a list, whichever it is. */
export interface ShareOps {
	load(): Promise<SharesResponse>;
	save(request: SharesRequest): Promise<SharesResponse>;
	/** Administrators only: the count of people for a draft. */
	preview(user: number[], group: number[]): Promise<SharesPreview>;
}

export type Draft = ShareEntryView[];

/** The identity of an entry: a person and a group can share an id. */
export const keyOf = (e: { kind: PrincipalKind; id: number }) => `${e.kind}:${e.id}`;

/** Groups first, then by name, as the server lists them. */
export function sorted(entries: Draft): Draft {
	return [...entries].sort(
		(a, b) =>
			(a.kind === b.kind ? 0 : a.kind === 'group' ? -1 : 1) ||
			a.name.localeCompare(b.name) ||
			a.id - b.id
	);
}

/** True when two lists give the same people and groups the same levels, in any order. */
export function sameEntries(a: ShareEntry[], b: ShareEntry[]): boolean {
	if (a.length !== b.length) return false;
	const levels = new Map(a.map((e) => [keyOf(e), e.level]));
	return b.every((e) => levels.get(keyOf(e)) === e.level);
}

/** Something to save: the draft differs from what the server holds. */
export const isDirty = (saved: ShareEntry[], draft: ShareEntry[]) => !sameEntries(saved, draft);

/** How many entries differ: added, removed or given another level. */
export function changeCount(saved: ShareEntry[], draft: ShareEntry[]): number {
	const before = new Map(saved.map((e) => [keyOf(e), e.level]));
	const after = new Map(draft.map((e) => [keyOf(e), e.level]));
	let count = 0;
	for (const [key, level] of after) if (before.get(key) !== level) count++;
	for (const key of before.keys()) if (!after.has(key)) count++;
	return count;
}

export const isFull = (draft: Draft) => draft.length >= MAX_SHARE_ENTRIES;

/** Adds a person or a group; one already there, or past the limit, changes nothing. */
export function addEntry(
	draft: Draft,
	who: { kind: PrincipalKind; id: number; name: string },
	level: ShareLevel = 'read'
): Draft {
	if (isFull(draft) || draft.some((e) => keyOf(e) === keyOf(who))) return draft;
	return sorted([
		...draft,
		{
			kind: who.kind,
			id: who.id,
			name: who.name,
			level,
			disabled: false,
			directoryMissing: false
		}
	]);
}

export const removeEntry = (draft: Draft, who: { kind: PrincipalKind; id: number }): Draft =>
	draft.filter((e) => keyOf(e) !== keyOf(who));

export const setLevel = (
	draft: Draft,
	who: { kind: PrincipalKind; id: number },
	level: ShareLevel
): Draft => draft.map((e) => (keyOf(e) === keyOf(who) ? { ...e, level } : e));

/** The body of the PUT: ids and levels only. */
export const toRequest = (draft: Draft): SharesRequest => ({
	entries: draft.map(({ kind, id, level }) => ({ kind, id, level }))
});

/** The ids of a draft, as the preview asks for them. */
export function idsOf(draft: Draft): { user: number[]; group: number[] } {
	return {
		user: draft.filter((e) => e.kind === 'user').map((e) => e.id),
		group: draft.filter((e) => e.kind === 'group').map((e) => e.id)
	};
}
