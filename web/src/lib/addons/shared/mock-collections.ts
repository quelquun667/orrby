/*
 * The in-memory part the Calendar's and the Reminders' mocks share
 * (`npm run dev:mock`, the tests): calendars (or lists) of the caller, the
 * shares of the ones they own, and the rules the screens rely on (ceiling of
 * 50, the last one stays, 404 for what is not visible, 403 for an owner's
 * action, who gets the count of people). Fictional data only.
 */
import { ApiError } from '#lib/api/client.ts';
import { api } from '#lib/api/index.ts';
import type { FieldErrors, Principal } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { MAX_COLLECTIONS, PALETTE_NAMES, groups, type ColumnItem } from './collections.ts';
import type {
	ShareEntry,
	ShareEntryView,
	SharesPreview,
	SharesRequest,
	SharesResponse
} from './sharing';

export interface MockCollection extends ColumnItem {
	/** Of the owner's share: who may do what. */
	entries: ShareEntry[];
}

export interface MockCodes {
	notOwner: string;
	last: string;
	tooMany: string;
}

/** How many people stand behind a group in the mock's directory. */
const GROUP_SIZE = 3;

export function createCollectionStore(codes: MockCodes, seed: Omit<MockCollection, 'entries'>[]) {
	const rows: MockCollection[] = seed.map((s) => ({ ...s, entries: [] }));
	let next = 100;

	const view = (c: MockCollection): ColumnItem => {
		const { entries, ...item } = c;
		return { ...item, shared: c.owner === null ? entries.length : 0 };
	};
	const visible = (id: string) => {
		const row = rows.find((c) => c.id === id);
		if (!row) throw new ApiError(404, 'not_found', 'Not found');
		return row;
	};
	const owned = (id: string) => {
		const row = visible(id);
		if (row.level !== 'owner')
			throw new ApiError(403, codes.notOwner as never, 'Not the owner');
		return row;
	};

	async function named(entries: ShareEntry[]): Promise<ShareEntryView[]> {
		const found: Principal[] = (await api.teams.access.principals('')).principals;
		return groupsFirst(
			entries.map((e) => ({
				...e,
				name: found.find((p) => p.kind === e.kind && p.id === e.id)?.name ?? `#${e.id}`,
				disabled: false,
				directoryMissing: false
			}))
		);
	}
	const groupsFirst = (list: ShareEntryView[]) =>
		[...list].sort(
			(a, b) =>
				(a.kind === b.kind ? 0 : a.kind === 'group' ? -1 : 1) ||
				a.name.localeCompare(b.name)
		);
	const peopleOf = (entries: ShareEntry[]) =>
		new Set(
			entries.flatMap((e) =>
				e.kind === 'user'
					? [`u${e.id}`]
					: Array.from({ length: GROUP_SIZE }, (_, i) => `u${e.id * 10 + i}`)
			)
		).size;
	const isAdmin = () => session.user?.isAdmin === true;

	return {
		rows,
		/** The visible ones as the column shows them. */
		list: () => rows.map(view),
		item: view,
		visible,
		owned,
		create(input: { name?: string; colour?: string }) {
			if (rows.filter((c) => c.owner === null).length >= MAX_COLLECTIONS)
				throw new ApiError(409, codes.tooMany as never, 'Too many');
			const row: MockCollection = {
				id: `c${next++}`,
				name: input.name ?? '',
				legacy: false,
				colour: input.colour ?? PALETTE_NAMES[rows.length % PALETTE_NAMES.length],
				level: 'owner',
				owner: null,
				hidden: false,
				myColour: null,
				ordering: rows.length,
				shared: 0,
				entries: []
			};
			rows.push(row);
			return view(row);
		},
		update(id: string, input: { name?: string; colour?: string; ordering?: number }) {
			const row = owned(id);
			if (input.name !== undefined) row.name = input.name;
			if (input.colour !== undefined) row.colour = input.colour;
			if (input.ordering !== undefined) row.ordering = input.ordering;
			return view(row);
		},
		remove(id: string) {
			const row = owned(id);
			if (rows.filter((c) => c.owner === null).length <= 1)
				throw new ApiError(409, codes.last as never, 'Last one');
			rows.splice(rows.indexOf(row), 1);
		},
		setView(
			id: string,
			input: { hidden?: boolean; colour?: string | null; ordering?: number }
		) {
			const row = visible(id);
			if (input.hidden !== undefined) row.hidden = input.hidden;
			if (input.colour !== undefined) row.myColour = input.colour;
			if (input.ordering !== undefined) row.ordering = input.ordering;
			return view(row);
		},
		async shares(id: string): Promise<SharesResponse> {
			const row = owned(id);
			return {
				entries: await named(row.entries),
				...(isAdmin() ? { people: peopleOf(row.entries) } : {})
			};
		},
		async setShares(id: string, request: SharesRequest): Promise<SharesResponse> {
			const row = owned(id);
			if (request.entries.length > 200) throw fields('entries', 'too_many');
			const found = (await api.teams.access.principals('')).principals;
			for (const e of request.entries) {
				if (!found.some((p) => p.kind === e.kind && p.id === e.id))
					throw fields(e.kind === 'user' ? 'users' : 'groups', 'unknown');
			}
			row.entries = request.entries.map((e) => ({ ...e }));
			return {
				entries: await named(row.entries),
				...(isAdmin() ? { people: peopleOf(row.entries) } : {})
			};
		},
		async preview(id: string, user: number[], group: number[]): Promise<SharesPreview> {
			owned(id);
			if (!isAdmin()) throw new ApiError(404, 'not_found', 'Not found');
			return {
				people: peopleOf([
					...user.map((n) => ({ kind: 'user' as const, id: n, level: 'read' as const })),
					...group.map((n) => ({ kind: 'group' as const, id: n, level: 'read' as const }))
				])
			};
		},
		/** Tests and captures: gives a calendar a share without the dialog. */
		seedShare(id: string, entries: ShareEntry[]) {
			visible(id).entries = entries;
		},
		/** The calendar a new item goes to: the first one the caller owns. */
		defaultId: () => groups(rows.map(view)).mine[0]?.id
	};
}

function fields(field: string, code: string) {
	return new ApiError(422, 'validation', 'Invalid', {
		fields: { [field]: code } as FieldErrors
	});
}
