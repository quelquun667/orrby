/*
 * What the Notes list shows, as pure functions of the notes the screen has
 * loaded: the displayed title, the order (pinned first, then the sort) and
 * the groups. The server decides which notes are on a page; the order on
 * screen is always this one, so an edited note moves to its place at once.
 */
import type { LinkedFolder, NoteLabel, NoteLink, NoteSummary } from './types';

export type NotesSort = 'updated' | 'title';
export type NotesGroupBy = 'none' | 'notebook' | 'tag' | 'folder';

/** The title of a note, or the start of its text when it has none, or `fallback`. */
export function noteTitle(note: Pick<NoteSummary, 'title' | 'excerpt'>, fallback: string): string {
	if (note.title.trim() !== '') return note.title;
	const start = note.excerpt.trim();
	if (start === '') return fallback;
	return start.length > 60 ? `${start.slice(0, 60).trim()}…` : start;
}

/** The start of a text on one line, at most 160 characters, as the server cuts it. */
export function excerptOf(body: string): string {
	const line = body.split(/\s+/).filter(Boolean).join(' ');
	return line.length > 160 ? `${line.slice(0, 160).trim()}…` : line;
}

const fold = (text: string) => text.trim().toLowerCase();

/** Pinned first; then the most recently changed first, or by title (case ignored, ids break ties). */
export function sortNotes(notes: readonly NoteSummary[], sort: NotesSort): NoteSummary[] {
	return [...notes].sort((a, b) => {
		if (a.pinned !== b.pinned) return a.pinned ? -1 : 1;
		const order =
			sort === 'title'
				? fold(a.title).localeCompare(fold(b.title))
				: a.updated === b.updated
					? 0
					: a.updated < b.updated
						? 1
						: -1;
		return order || (a.id < b.id ? -1 : 1);
	});
}

export interface NoteGroup {
	/** Stable key for the list: `pinned`, `none`, `notebook:3`, `tag:5`, `folder:<node id>`. */
	key: string;
	kind: 'pinned' | 'notebook' | 'tag' | 'folder' | 'none';
	/** The name of a notebook, tag or linked folder; null for the others. */
	name: string | null;
	/** A linked folder: where it is, from its space root. */
	detail?: string | null;
	/** A linked folder that is in the trash. */
	trashed?: boolean;
	notes: NoteSummary[];
}

/**
 * The sorted notes in groups: the pinned ones first, then, when `by` is
 * `notebook` or `tag`, one group per label that has a note (by name; a note
 * with several tags is in each of them), then the notes without one. With
 * `none` there is a single group without a heading. With `folder`, one group
 * per linked folder that is still there (live or in the trash), by name, then
 * the notes linked to no folder (`linkedFolders` of each note).
 */
export function groupNotes(
	notes: readonly NoteSummary[],
	sort: NotesSort,
	by: NotesGroupBy,
	notebooks: readonly NoteLabel[],
	tags: readonly NoteLabel[]
): NoteGroup[] {
	const sorted = sortNotes(notes, sort);
	const groups: NoteGroup[] = [];
	const pinned = sorted.filter((n) => n.pinned);
	if (pinned.length > 0)
		groups.push({ key: 'pinned', kind: 'pinned', name: null, notes: pinned });
	const rest = sorted.filter((n) => !n.pinned);
	if (by === 'none') {
		if (rest.length > 0) groups.push({ key: 'none', kind: 'none', name: null, notes: rest });
		return groups;
	}
	if (by === 'folder') return [...groups, ...groupByFolder(rest)];
	const labels = by === 'notebook' ? notebooks : tags;
	for (const label of labels) {
		const inside = rest.filter((n) =>
			by === 'notebook' ? n.notebookId === label.id : n.tagIds.includes(label.id)
		);
		if (inside.length > 0) {
			groups.push({ key: `${by}:${label.id}`, kind: by, name: label.name, notes: inside });
		}
	}
	const known = new Set(labels.map((l) => l.id));
	const without = rest.filter((n) =>
		by === 'notebook'
			? n.notebookId === null || !known.has(n.notebookId)
			: !n.tagIds.some((id) => known.has(id))
	);
	if (without.length > 0) groups.push({ key: 'none', kind: 'none', name: null, notes: without });
	return groups;
}

/** The folders among a note's links that are still there (live or in the trash), in link order. */
export function foldersOf(links: readonly NoteLink[]): LinkedFolder[] {
	return links.flatMap((l) =>
		l.isDir === true &&
		l.nodeId !== null &&
		l.name !== null &&
		(l.state === 'live' || l.state === 'trashed')
			? [
					{
						nodeId: l.nodeId,
						name: l.name,
						path: l.path ?? '',
						trashed: l.state === 'trashed'
					}
				]
			: []
	);
}

/** The linked folders still there, and the notes linked to none of them. */
function groupByFolder(notes: readonly NoteSummary[]): NoteGroup[] {
	const folders = new Map<string, NoteGroup>();
	const without: NoteSummary[] = [];
	for (const note of notes) {
		for (const folder of note.linkedFolders) {
			const key = `folder:${folder.nodeId}`;
			let group = folders.get(key);
			if (!group) {
				group = {
					key,
					kind: 'folder',
					name: folder.name,
					detail: folder.path,
					trashed: folder.trashed,
					notes: []
				};
				folders.set(key, group);
			}
			if (!group.notes.includes(note)) group.notes.push(note);
		}
		if (note.linkedFolders.length === 0) without.push(note);
	}
	const sorted = [...folders.values()].sort(
		(a, b) => fold(a.name ?? '').localeCompare(fold(b.name ?? '')) || (a.key < b.key ? -1 : 1)
	);
	if (without.length > 0) {
		sorted.push({ key: 'none', kind: 'none', name: null, notes: without });
	}
	return sorted;
}
