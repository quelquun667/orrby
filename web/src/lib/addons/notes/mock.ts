/*
 * The in-memory Notes API (types.ts) for `npm run dev:mock` and the tests:
 * Alex's notes, notebooks and tags, with the rules of the server (pinned
 * first, sorts, filters, cursor, 1 MiB, names unique with case ignored,
 * 404 for what does not exist). Fictional data only.
 */
import { ApiError } from '#lib/api/client.ts';
import type {
	Note,
	NoteInput,
	NoteLabel,
	NoteLink,
	NoteListQuery,
	NotesApi,
	NoteSummary
} from './types';
import { foldersOf } from './view.ts';

const MAX_BODY = 1024 * 1024;

interface Store {
	notes: Note[];
	notebooks: Omit<NoteLabel, 'notes'>[];
	tags: Omit<NoteLabel, 'notes'>[];
	links: Map<string, NoteLink[]>;
	nextLabel: number;
	nextLink: number;
	nextNote: number;
	now: number;
}

function seed(): Store {
	const at = (day: number, hour: number) => new Date(Date.UTC(2026, 10, day, hour)).toISOString();
	const note = (
		id: string,
		title: string,
		body: string,
		notebookId: number | null,
		tagIds: number[],
		pinned: boolean,
		day: number
	): Note => ({
		id,
		title,
		body,
		notebookId,
		tagIds,
		pinned,
		created: at(day, 9),
		updated: at(day + 1, 18)
	});
	return {
		notes: [
			note(
				'4815162342',
				'Réunion budget',
				'# Ordre du jour\n\n- Devis de Camille\n- Facture de Léo',
				1,
				[1],
				true,
				3
			),
			note(
				'2718281828',
				'Vacances à Étretat',
				'Réserver le gîte, prévoir le train du **vendredi**.',
				2,
				[2],
				false,
				8
			),
			note(
				'1414213562',
				'Reading list',
				'- *The Left Hand of Darkness*\n- *Piranesi*',
				2,
				[],
				false,
				12
			),
			note('1732050807', '', 'Idée : ranger les photos par année.', null, [2], false, 14)
		],
		notebooks: [
			{ id: 1, name: 'Travail', created: at(1, 9) },
			{ id: 2, name: 'Perso', created: at(1, 10) }
		],
		tags: [
			{ id: 1, name: 'urgent', created: at(1, 9) },
			{ id: 2, name: 'idées', created: at(2, 9) }
		],
		links: new Map([
			[
				'4815162342',
				[
					{
						linkId: 1,
						state: 'live',
						nodeId: 'n-devis',
						name: 'Devis 2026.pdf',
						path: '/Travail/Devis 2026.pdf',
						isDir: false
					},
					{ linkId: 2, state: 'gone', nodeId: null, name: null, path: null, isDir: null }
				]
			]
		]),
		nextLabel: 3,
		nextLink: 3,
		nextNote: 1000,
		now: Date.UTC(2026, 10, 17, 9)
	};
}

const key = (s: string) => s.trim().toLowerCase();

function notFound(): never {
	throw new ApiError(404, 'not_found', 'not found');
}

function excerpt(body: string): string {
	const line = body.split(/\s+/).filter(Boolean).join(' ');
	return line.length > 160 ? `${line.slice(0, 160).trim()}…` : line;
}

function summary(n: Note, links: readonly NoteLink[] = []): NoteSummary {
	const { body, ...rest } = n;
	return { ...rest, excerpt: excerpt(body), linkedFolders: foldersOf(links) };
}

/** A new in-memory Notes API with Alex's demo data. */
export function createMockNotesApi(): NotesApi {
	const s = seed();
	const tick = () => new Date((s.now += 1000)).toISOString();
	const find = (id: string) => s.notes.find((n) => n.id === id) ?? notFound();
	const label = (list: Omit<NoteLabel, 'notes'>[], id: number) =>
		list.find((l) => l.id === id) ?? notFound();
	const count = (kind: 'notebooks' | 'tags', id: number) =>
		s.notes.filter((n) => (kind === 'notebooks' ? n.notebookId === id : n.tagIds.includes(id)))
			.length;

	function check(input: NoteInput) {
		if (input.body !== undefined && new TextEncoder().encode(input.body).length > MAX_BODY) {
			throw new ApiError(413, 'notes_body_too_large', 'the text is over 1 MiB');
		}
		if (input.title !== undefined && input.title.trim().length > 300) {
			throw new ApiError(422, 'validation', 'invalid fields', {
				fields: { title: 'too_long' }
			});
		}
		if (input.notebookId != null) label(s.notebooks, input.notebookId);
		for (const t of input.tagIds ?? []) label(s.tags, t);
	}

	function labels(kind: 'notebooks' | 'tags') {
		const list = kind === 'notebooks' ? s.notebooks : s.tags;
		const max = kind === 'notebooks' ? 100 : 50;
		return {
			list: () =>
				[...list]
					.sort((a, b) => key(a.name).localeCompare(key(b.name)) || a.id - b.id)
					.map((l) => ({ ...l, notes: count(kind, l.id) })),
			save: (name: string, id?: number): NoteLabel => {
				name = name.trim();
				if (!name)
					throw new ApiError(422, 'validation', 'invalid fields', {
						fields: { name: 'required' }
					});
				if (name.length > max)
					throw new ApiError(422, 'validation', 'invalid fields', {
						fields: { name: 'too_long' }
					});
				if (list.some((l) => l.id !== id && key(l.name) === key(name))) {
					throw new ApiError(409, 'notes_name_taken', 'the name is taken');
				}
				const l =
					id === undefined
						? { id: s.nextLabel++, name, created: tick() }
						: label(list, id);
				l.name = name;
				if (id === undefined) list.push(l);
				return { ...l, notes: count(kind, l.id) };
			},
			remove: (id: number) => {
				label(list, id);
				list.splice(
					list.findIndex((l) => l.id === id),
					1
				);
				for (const n of s.notes) {
					if (kind === 'notebooks' && n.notebookId === id) n.notebookId = null;
					if (kind === 'tags') n.tagIds = n.tagIds.filter((t) => t !== id);
				}
			}
		};
	}
	const notebooks = labels('notebooks');
	const tags = labels('tags');

	return {
		async listNotes(q: NoteListQuery = {}) {
			const sort = q.sort ?? 'updated';
			const desc = (q.order ?? (sort === 'title' ? 'asc' : 'desc')) === 'desc';
			const sortKey = (n: Note) => (sort === 'title' ? key(n.title) : n[sort]);
			let list = s.notes.filter(
				(n) =>
					(q.notebook === undefined ||
						n.notebookId === (q.notebook === 'none' ? null : q.notebook)) &&
					(q.tag === undefined || n.tagIds.includes(q.tag)) &&
					(q.node === undefined ||
						(s.links.get(n.id) ?? []).some((l) => l.nodeId === q.node))
			);
			list = list.sort((a, b) => {
				if (a.pinned !== b.pinned) return a.pinned ? -1 : 1;
				const c =
					sortKey(a) < sortKey(b)
						? -1
						: sortKey(a) > sortKey(b)
							? 1
							: a.id < b.id
								? -1
								: 1;
				return desc ? -c : c;
			});
			const start = q.cursor ? Number(q.cursor) : 0;
			const limit = q.limit ?? 50;
			const page = list.slice(start, start + limit);
			return {
				notes: page.map((n) => summary(n, s.links.get(n.id))),
				nextCursor: start + limit < list.length ? String(start + limit) : null
			};
		},
		async createNote(input) {
			check(input);
			const now = tick();
			const n: Note = {
				id: String(s.nextNote++),
				title: input.title?.trim() ?? '',
				body: input.body ?? '',
				notebookId: input.notebookId ?? null,
				tagIds: [...new Set(input.tagIds ?? [])].sort((a, b) => a - b),
				pinned: input.pinned ?? false,
				created: now,
				updated: now
			};
			s.notes.push(n);
			return { ...n };
		},
		async getNote(id) {
			return { ...find(id) };
		},
		async updateNote(id, input) {
			const n = find(id);
			check(input);
			const edited =
				input.title !== undefined ||
				input.body !== undefined ||
				input.notebookId !== undefined ||
				input.tagIds !== undefined;
			if (input.title !== undefined) n.title = input.title.trim();
			if (input.body !== undefined) n.body = input.body;
			if (input.notebookId !== undefined) n.notebookId = input.notebookId;
			if (input.tagIds !== undefined)
				n.tagIds = [...new Set(input.tagIds)].sort((a, b) => a - b);
			if (input.pinned !== undefined) n.pinned = input.pinned;
			if (edited) n.updated = tick();
			return { ...n };
		},
		async deleteNote(id) {
			find(id);
			s.notes = s.notes.filter((n) => n.id !== id);
			s.links.delete(id);
		},
		async noteLinks(id) {
			find(id);
			return { links: [...(s.links.get(id) ?? [])] };
		},
		async linkNote(id, nodeId) {
			find(id);
			const list = s.links.get(id) ?? [];
			if (list.some((l) => l.nodeId === nodeId)) return;
			list.push({
				linkId: s.nextLink++,
				state: 'live',
				nodeId,
				name: nodeId,
				path: `/${nodeId}`,
				isDir: false
			});
			s.links.set(id, list);
		},
		async unlinkNote(id, linkId) {
			find(id);
			s.links.set(
				id,
				(s.links.get(id) ?? []).filter((l) => l.linkId !== linkId)
			);
		},
		async searchNotes(q, limit = 20) {
			const fold = (t: string) => t.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase();
			const words = fold(q)
				.split(/[^\p{L}\p{N}]+/u)
				.filter(Boolean);
			if (words.length === 0) return { notes: [] };
			const hits = s.notes.filter((n) => {
				const text = fold(`${n.title} ${n.body}`).split(/[^\p{L}\p{N}]+/u);
				return words.every((w) => text.some((t) => t.startsWith(w)));
			});
			return {
				notes: hits.slice(0, limit).map((n) => ({
					id: n.id,
					title: n.title || excerpt(n.body).slice(0, 80),
					snippet: excerpt(n.body),
					notebookId: n.notebookId,
					updated: n.updated
				}))
			};
		},
		async notebooks() {
			return { notebooks: notebooks.list() };
		},
		createNotebook: async (name) => notebooks.save(name),
		renameNotebook: async (id, name) => notebooks.save(name, id),
		deleteNotebook: async (id) => notebooks.remove(id),
		async tags() {
			return { tags: tags.list() };
		},
		createTag: async (name) => tags.save(name),
		renameTag: async (id, name) => tags.save(name, id),
		deleteTag: async (id) => tags.remove(id)
	};
}
