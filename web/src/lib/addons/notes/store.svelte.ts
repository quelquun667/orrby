/*
 * What the Notes screen knows: the notes loaded so far (summaries), the
 * notebooks and tags, the sort, grouping and filter chosen, and the search.
 * The editor tells it about every note it saves, so the list follows what is
 * typed without asking the server again.
 */
import type {
	Note,
	NoteLabel,
	NoteLink,
	NoteListQuery,
	NoteSearchHit,
	NotesApi,
	NoteSummary
} from './types';
import {
	excerptOf,
	groupNotes,
	type NoteGroup,
	type NotesGroupBy,
	type NotesSort,
	foldersOf
} from './view.ts';

/** What the list is limited to: everything, a notebook, no notebook, or a tag. */
export type NotesFilter =
	| { kind: 'all' }
	| { kind: 'none' }
	| { kind: 'notebook'; id: number }
	| { kind: 'tag'; id: number };

const PAGE = 100;
const SEARCH_WAIT = 250;

export class NotesStore {
	readonly api: NotesApi;

	notes = $state.raw<NoteSummary[]>([]);
	notebooks = $state.raw<NoteLabel[]>([]);
	tags = $state.raw<NoteLabel[]>([]);
	nextCursor = $state<string | null>(null);
	phase = $state<'loading' | 'ready' | 'failed'>('loading');
	moreFailed = $state(false);
	sort = $state<NotesSort>('updated');
	groupBy = $state<NotesGroupBy>('none');
	filter = $state.raw<NotesFilter>({ kind: 'all' });
	query = $state('');
	/** The search results; null while nothing is searched. */
	hits = $state.raw<NoteSearchHit[] | null>(null);
	searchFailed = $state(false);

	groups: NoteGroup[] = $derived(
		groupNotes(this.notes, this.sort, this.groupBy, this.notebooks, this.tags)
	);

	#loads = 0;
	#searches = 0;
	#timer: ReturnType<typeof setTimeout> | null = null;

	constructor(api: NotesApi) {
		this.api = api;
	}

	#listQuery(): NoteListQuery {
		const q: NoteListQuery = { sort: this.sort, limit: PAGE };
		if (this.filter.kind === 'none') q.notebook = 'none';
		if (this.filter.kind === 'notebook') q.notebook = this.filter.id;
		if (this.filter.kind === 'tag') q.tag = this.filter.id;
		return q;
	}

	/** The first page with the current sort and filter, and the labels. */
	async load() {
		const run = ++this.#loads;
		this.phase = 'loading';
		this.moreFailed = false;
		try {
			const [list, notebooks, tags] = await Promise.all([
				this.api.listNotes(this.#listQuery()),
				this.api.notebooks(),
				this.api.tags()
			]);
			if (run !== this.#loads) return;
			this.notes = list.notes;
			this.nextCursor = list.nextCursor;
			this.notebooks = notebooks.notebooks;
			this.tags = tags.tags;
			this.phase = 'ready';
		} catch {
			if (run === this.#loads) this.phase = 'failed';
		}
	}

	async loadMore() {
		const cursor = this.nextCursor;
		if (cursor === null) return;
		const run = this.#loads;
		this.moreFailed = false;
		try {
			const list = await this.api.listNotes({ ...this.#listQuery(), cursor });
			if (run !== this.#loads) return;
			const known = this.notes.map((n) => n.id);
			this.notes = [...this.notes, ...list.notes.filter((n) => !known.includes(n.id))];
			this.nextCursor = list.nextCursor;
		} catch {
			if (run === this.#loads) this.moreFailed = true;
		}
	}

	async refreshLabels() {
		const [notebooks, tags] = await Promise.all([this.api.notebooks(), this.api.tags()]);
		this.notebooks = notebooks.notebooks;
		this.tags = tags.tags;
	}

	setSort(sort: NotesSort) {
		if (sort === this.sort) return;
		this.sort = sort;
		void this.load();
	}

	setGroupBy(by: NotesGroupBy) {
		this.groupBy = by;
	}

	/**
	 * The links of a note, as the editor knows them now (it linked, unlinked
	 * or restored): the list's folder groups follow without a request.
	 */
	setLinks(id: string, links: readonly NoteLink[]) {
		const linkedFolders = foldersOf(links);
		this.notes = this.notes.map((n) => (n.id === id ? { ...n, linkedFolders } : n));
	}

	/**
	 * Reads the list again without showing the loading state: what changed
	 * elsewhere (a linked folder trashed from another tab or device) shows in
	 * the folder groups. It reads every page already on screen, up to the
	 * cursor reached; a failure keeps the list as it is.
	 */
	async refreshLinks() {
		if (this.phase !== 'ready') return;
		const run = this.#loads;
		const reached = this.nextCursor;
		const fresh: Record<string, NoteSummary['linkedFolders']> = {};
		try {
			let cursor: string | undefined;
			for (let page = 0; page < 100; page++) {
				const list = await this.api.listNotes({ ...this.#listQuery(), cursor });
				if (run !== this.#loads || this.phase !== 'ready') return;
				for (const f of list.notes) fresh[f.id] = f.linkedFolders;
				if (list.nextCursor === null || list.nextCursor === reached) break;
				cursor = list.nextCursor;
			}
			this.notes = this.notes.map((n) => {
				const linkedFolders = fresh[n.id];
				return linkedFolders ? { ...n, linkedFolders } : n;
			});
		} catch {
			// The list on screen stays.
		}
	}

	setFilter(filter: NotesFilter) {
		this.filter = filter;
		void this.load();
	}

	/** True when `note` belongs in the list as filtered. */
	#matches(note: Pick<Note, 'notebookId' | 'tagIds'>): boolean {
		const f = this.filter;
		if (f.kind === 'none') return note.notebookId === null;
		if (f.kind === 'notebook') return note.notebookId === f.id;
		if (f.kind === 'tag') return note.tagIds.includes(f.id);
		return true;
	}

	/** A note was created or saved: shows it in the list as it now is. */
	applyNote(note: Note) {
		const summary: NoteSummary = {
			id: note.id,
			title: note.title,
			excerpt: excerptOf(note.body),
			notebookId: note.notebookId,
			tagIds: note.tagIds,
			pinned: note.pinned,
			created: note.created,
			updated: note.updated,
			linkedFolders: this.notes.find((n) => n.id === note.id)?.linkedFolders ?? []
		};
		const rest = this.notes.filter((n) => n.id !== note.id);
		this.notes = this.#matches(note) ? [...rest, summary] : rest;
		if (this.hits) {
			this.hits = this.hits.map((h) =>
				h.id === note.id
					? {
							...h,
							title: note.title,
							notebookId: note.notebookId,
							updated: note.updated
						}
					: h
			);
		}
		void this.#countLabels();
	}

	removeNote(id: string) {
		this.notes = this.notes.filter((n) => n.id !== id);
		if (this.hits) this.hits = this.hits.filter((h) => h.id !== id);
		void this.#countLabels();
	}

	/** The counts next to the notebooks and tags follow the notes. */
	async #countLabels() {
		try {
			await this.refreshLabels();
		} catch {
			// The counts are an extra: the next load sets them right.
		}
	}

	setQuery(query: string) {
		this.query = query;
		if (this.#timer !== null) clearTimeout(this.#timer);
		this.#timer = null;
		++this.#searches;
		if (query.trim() === '') {
			this.hits = null;
			this.searchFailed = false;
			return;
		}
		this.#timer = setTimeout(() => {
			this.#timer = null;
			void this.search();
		}, SEARCH_WAIT);
	}

	async search() {
		const q = this.query.trim();
		if (q === '') return;
		const run = ++this.#searches;
		try {
			const response = await this.api.searchNotes(q.slice(0, 200), 50);
			if (run !== this.#searches) return;
			this.hits = response.notes;
			this.searchFailed = false;
		} catch {
			if (run !== this.#searches) return;
			this.hits = null;
			this.searchFailed = true;
		}
	}

	dispose() {
		if (this.#timer !== null) clearTimeout(this.#timer);
		this.#timer = null;
		this.#loads++;
		this.#searches++;
	}
}
