/*
 * The API contract of the Notes addon (internal/addons/notes), served under
 * /api/v1/addons/notes/ once an admin has added it, behind a session.
 *
 * A note is private to its author in v0.2: every route that names a note,
 * notebook or tag of another account answers 404 `not_found`, exactly as
 * for one that does not exist, administrators included. The body is
 * Markdown, at most 1 MiB of UTF-8. A note is linked to files and folders
 * without its text naming them: the links live in the core.
 *
 * Errors (ApiErrorBody of api/types.ts):
 *  - `bad_request` (400): a malformed body or query, an unknown field;
 *  - `not_found` (404): no such note, notebook, tag, node or link, or one
 *    the caller may not see;
 *  - `notes_name_taken` (409): the caller already has a notebook or tag of
 *    this name (case ignored);
 *  - `notes_too_many_links` (409): the note already has 1000 links to
 *    files and folders that exist;
 *  - `notes_body_too_large` (413): a body over 1 MiB;
 *  - `notes_too_many_notes` (409): the account has 20,000 notes (creation);
 *  - `notes_too_much_text` (409): the notes of the account hold 256 MiB of
 *    text (creation, or a change that makes a note grow; a change that does
 *    not grow it always works);
 *  - `notes_disk_full` (507): the disk of the server is short of room (the
 *    margin of the uploads, 1 GiB, is kept free); no figure is given. It is
 *    a server problem, so the editor tries again by itself;
 *  - `validation` (422) with `fields`: `title` (too_long: 300 characters,
 *    invalid: a control or invisible format character such as U+202E),
 *    `name` (required, too_long: 100 for a
 *    notebook, 50 for a tag, invalid), `notebookId` (invalid), `tagIds`
 *    (too_long: 100 tags, invalid);
 *  - `addon_not_found` (404) when Notes is not added, `addon_in_error`
 *    (503) when it is in error (the core answers both).
 *
 * Routes (paths under /api/v1/addons/notes):
 *  GET    /notes                     listNotes     NoteList
 *  POST   /notes                     createNote    201 Note
 *  GET    /notes/{id}                getNote       Note
 *  PATCH  /notes/{id}                updateNote    Note
 *  DELETE /notes/{id}                deleteNote    204 (its links go too)
 *  GET    /notes/{id}/links          noteLinks     NoteLinks
 *  PUT    /notes/{id}/links/{nodeId} linkNote      204 (twice: no-op)
 *  DELETE /notes/{id}/links/{linkId} unlinkNote    204 (another note's link: nothing happens)
 *  GET    /search?q=&limit=          searchNotes   NoteSearchResponse
 *  GET    /notebooks                 notebooks     NotebookList
 *  POST   /notebooks                 createNotebook 201 NoteLabel
 *  PATCH  /notebooks/{id}            renameNotebook NoteLabel
 *  DELETE /notebooks/{id}            deleteNotebook 204 (its notes stay, without notebook)
 *  GET    /tags                      tags          TagList
 *  POST   /tags                      createTag     201 NoteLabel
 *  PATCH  /tags/{id}                 renameTag     NoteLabel
 *  DELETE /tags/{id}                 deleteTag     204 (taken off its notes)
 */

/** A note's id: a decimal number below 2^53, drawn at random. */
export type NoteId = string;

/** A note in a listing: its text cut to an excerpt. */
export interface NoteSummary {
	id: NoteId;
	/** "" for a note without title; the app then shows its first line. */
	title: string;
	/** The start of the text on one line, at most 160 characters. */
	excerpt: string;
	notebookId: number | null;
	/** Sorted, without duplicates. */
	tagIds: number[];
	pinned: boolean;
	/** ISO 8601, UTC, milliseconds ("2026-11-17T09:00:00.000Z"). */
	created: string;
	/** Changed by an edit of the title, text, notebook or tags; not by a pin. */
	updated: string;
	/**
	 * The folders the note is linked to that are still there (live or in the
	 * trash), as the caller sees them: what the list groups by. In the list
	 * only; the store keeps it in step when a note is linked or unlinked.
	 */
	linkedFolders: LinkedFolder[];
}

export interface LinkedFolder {
	nodeId: string;
	name: string;
	/** From the space root ("/Projets"). */
	path: string;
	trashed: boolean;
}

/** A whole note (GET, POST and PATCH answer it). */
export interface Note extends Omit<NoteSummary, 'excerpt' | 'linkedFolders'> {
	/** Markdown, at most 1 MiB of UTF-8. */
	body: string;
}

/**
 * POST /notes and PATCH /notes/{id}: every field is optional (POST makes an
 * empty note). `notebookId: null` takes the note out of its notebook;
 * `tagIds` replaces the tags. A notebook or tag of another account: 404.
 */
export interface NoteInput {
	title?: string;
	body?: string;
	notebookId?: number | null;
	tagIds?: number[];
	pinned?: boolean;
}

export type NoteSort = 'updated' | 'created' | 'title';

/**
 * GET /notes?sort=&order=&notebook=&tag=&node=&cursor=&limit=: the caller's
 * notes, pinned first, then by `sort` (`updated` by default; `order` desc
 * by default for dates, asc for titles; titles compare with case ignored).
 * Filters: `notebook` (an id, or "none" for the notes without notebook),
 * `tag`, `node` (the notes linked to that file or folder: 404 when the
 * caller may not read it). `limit` 50 by default, 1 to 100. Pass
 * `nextCursor` back as `cursor` with the same sort and order (400
 * otherwise); it is null on the last page.
 */
export interface NoteListQuery {
	sort?: NoteSort;
	order?: 'asc' | 'desc';
	notebook?: number | 'none';
	tag?: number;
	node?: string;
	cursor?: string;
	limit?: number;
}

export interface NoteList {
	notes: NoteSummary[];
	nextCursor: string | null;
}

/** A notebook or a tag of the caller, with the number of its notes. */
export interface NoteLabel {
	id: number;
	name: string;
	notes: number;
	created: string;
}

/** GET /notebooks: by name, case ignored. */
export interface NotebookList {
	notebooks: NoteLabel[];
}

/** GET /tags: by name, case ignored. */
export interface TagList {
	tags: NoteLabel[];
}

/**
 * One file or folder linked to a note, as the caller may see it (see
 * docs/addons.md, "Who sees a link"): `nodeId`, `name`, `path` and `isDir`
 * only while it is `live` or `trashed`; `gone` (deleted for good) shows
 * "A linked item was deleted", `unavailable` tells nothing more.
 */
export interface NoteLink {
	linkId: number;
	state: 'live' | 'trashed' | 'gone' | 'unavailable';
	nodeId: string | null;
	name: string | null;
	/** From the space root ("/Projets/plan.txt"). */
	path: string | null;
	isDir: boolean | null;
}

export interface NoteLinks {
	links: NoteLink[];
}

/**
 * GET /search?q=&limit=: the caller's notes whose title or text holds every
 * word of `q` (each as the start of a word; accents and case ignored),
 * best first, titles counting more. Punctuation is not search syntax: it
 * is ignored. `q` at most 200 characters (400 otherwise); with no word,
 * no note. `limit` 20 by default, 1 to 100.
 */
export interface NoteSearchHit {
	id: NoteId;
	title: string;
	/** Plain text around the match, at most 200 characters. */
	snippet: string;
	notebookId: number | null;
	updated: string;
}

export interface NoteSearchResponse {
	notes: NoteSearchHit[];
}

/** The Notes API, real (client.ts) or in memory (mock.ts). */
export interface NotesApi {
	listNotes(query?: NoteListQuery): Promise<NoteList>;
	createNote(input: NoteInput): Promise<Note>;
	getNote(id: NoteId): Promise<Note>;
	updateNote(id: NoteId, input: NoteInput): Promise<Note>;
	deleteNote(id: NoteId): Promise<void>;
	noteLinks(id: NoteId): Promise<NoteLinks>;
	linkNote(id: NoteId, nodeId: string): Promise<void>;
	unlinkNote(id: NoteId, linkId: number): Promise<void>;
	searchNotes(q: string, limit?: number): Promise<NoteSearchResponse>;
	notebooks(): Promise<NotebookList>;
	createNotebook(name: string): Promise<NoteLabel>;
	renameNotebook(id: number, name: string): Promise<NoteLabel>;
	deleteNotebook(id: number): Promise<void>;
	tags(): Promise<TagList>;
	createTag(name: string): Promise<NoteLabel>;
	renameTag(id: number, name: string): Promise<NoteLabel>;
	deleteTag(id: number): Promise<void>;
}
