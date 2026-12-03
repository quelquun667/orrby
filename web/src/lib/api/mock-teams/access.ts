import { ApiError } from '../client.ts';
import type { AccessApi } from '../teams/access.ts';
import type {
	AccessEntry,
	EffectiveAccess,
	EntryLevel,
	NodeAccess,
	Principal,
	UpdateNodeAccessRequest,
	User
} from '../types.ts';
import type { MockTeamsContext } from './context.ts';

/*
 * The mock of api.teams.access (#273), for `npm run dev:mock` and the tests.
 * This file belongs to #273 alone.
 *
 * The rules are a copy of internal/access (Effective, Explain, MayManage,
 * Inherited, CopyInherited) and of the order of the checks of
 * internal/api/node_access.go, written as pure functions below;
 * access.test.ts runs them on the same cases as the Go tests, so the two
 * cannot drift apart silently.
 *
 * The demo world: the mock context gives neither a node's space, nor its
 * parent, nor its name. Every node is therefore taken as a folder right
 * under the root of the demo team space "Projets" (id 10), never in a
 * personal space (where the server answers 403); a node is named by its id,
 * which the window replaces with the item's name. On the root: the group
 * "Équipe" (every account but camille) writes, the group "Compta"
 * (camille) reads. Sign in as camille to see the window of a reader.
 */

/* ---- The rules, as internal/access ---- */

const rank: Record<EntryLevel, number> = { none: 0, drop: 1, read: 2, write: 3, full: 4 };

export interface MockPerson {
	userId: number;
	groupIds: readonly number[];
	/** By session; a token is never an administrator. */
	isAdmin: boolean;
}

export type MockSpace = { kind: 'personal'; ownerId: number } | { kind: 'shared' | 'mounted' };

/** One node of a chain: the node itself first, its space's root last. */
export interface MockNode {
	entries: readonly AccessEntry[];
	inherit: boolean;
	hidden: boolean;
}

const matches = (p: MockPerson, e: AccessEntry) =>
	e.principal.kind === 'user' ? e.principal.id === p.userId : p.groupIds.includes(e.principal.id);

const higher = (a: EntryLevel, b: EntryLevel) => (rank[b] > rank[a] ? b : a);

/** access.Effective */
export function effective(p: MockPerson, s: MockSpace, chain: readonly MockNode[]): EntryLevel {
	if (s.kind === 'personal') return p.userId === s.ownerId ? 'full' : 'none';
	if (p.isAdmin) return 'full';
	let level: EntryLevel = 'none';
	for (const n of chain) {
		for (const e of n.entries) if (matches(p, e)) level = higher(level, e.level);
		if (!n.inherit) break;
	}
	return level;
}

/** access.CanSee */
export function canSee(p: MockPerson, s: MockSpace, chain: readonly MockNode[]): boolean {
	return chain.length === 0 || !chain[0].hidden || effective(p, s, chain) !== 'none';
}

/** access.MayManage */
export function mayManage(p: MockPerson, s: MockSpace, chain: readonly MockNode[]): boolean {
	return s.kind !== 'personal' && effective(p, s, chain) === 'full';
}

export interface MockExplanation {
	level: EntryLevel;
	source: 'none' | 'entry' | 'owner' | 'admin';
	entry: AccessEntry | null;
	/** Index in the chain of the node holding the entry, -1 without one. */
	at: number;
	/** Index of the node where the inheritance stops, -1 when it reaches the root. */
	stopsAt: number;
	groups: number[];
	hidden: boolean;
}

/** access.Explain */
export function explain(p: MockPerson, s: MockSpace, chain: readonly MockNode[]): MockExplanation {
	const ex: MockExplanation = {
		level: effective(p, s, chain),
		source: 'none',
		entry: null,
		at: -1,
		stopsAt: -1,
		groups: [],
		hidden: false
	};
	let walked = chain.length;
	for (let i = 0; i < chain.length - 1; i++) {
		if (!chain[i].inherit) {
			ex.stopsAt = i;
			walked = i + 1;
			break;
		}
	}
	for (let i = 0; i < chain.length; i++) {
		if (!canSee(p, s, chain.slice(i))) {
			ex.hidden = true;
			break;
		}
	}
	for (const n of chain.slice(0, walked)) {
		for (const e of n.entries) {
			if (
				e.principal.kind === 'group' &&
				matches(p, e) &&
				!ex.groups.includes(e.principal.id)
			)
				ex.groups.push(e.principal.id);
		}
	}
	if (s.kind === 'personal') {
		if (p.userId === s.ownerId) ex.source = 'owner';
		return ex;
	}
	if (p.isAdmin) {
		ex.source = 'admin';
		return ex;
	}
	if (ex.level === 'none') return ex;
	for (let i = 0; i < walked; i++) {
		let best: AccessEntry | null = null;
		for (const e of chain[i].entries) {
			if (e.level !== ex.level || !matches(p, e)) continue;
			if (!best || (e.principal.kind === 'user' && best.principal.kind !== 'user')) best = e;
		}
		if (best) {
			Object.assign(ex, { source: 'entry', entry: best, at: i });
			return ex;
		}
	}
	return ex;
}

/** access.Inherited: what the first node inherits, nearest first, with the index of its node. */
export function inheritedOf(chain: readonly MockNode[]): { entries: AccessEntry[]; at: number[] } {
	const out = { entries: [] as AccessEntry[], at: [] as number[] };
	if (chain.length === 0 || (!chain[0].inherit && chain.length > 1)) return out;
	for (let i = 1; i < chain.length; i++) {
		for (const e of chain[i].entries) {
			out.entries.push(e);
			out.at.push(i);
		}
		if (!chain[i].inherit) break;
	}
	return out;
}

/** access.CopyInherited: own entries win; a person named twice above keeps the highest level; `none` is not copied. */
export function copyInherited(
	own: readonly AccessEntry[],
	inherited: readonly AccessEntry[]
): AccessEntry[] {
	const key = (e: AccessEntry) => `${e.principal.kind}:${e.principal.id}`;
	const out = own.map((e) => ({ ...e }));
	const named = new Set(own.map(key));
	const at = new Map<string, number>();
	for (const e of inherited) {
		const k = key(e);
		if (named.has(k) || e.level === 'none') continue;
		const i = at.get(k);
		if (i !== undefined) {
			out[i].level = higher(out[i].level, e.level);
			continue;
		}
		at.set(k, out.length);
		out.push({ ...e });
	}
	return out;
}

const invalidEntries = () =>
	new ApiError(422, 'validation', 'Check the permissions.', { fields: { entries: 'invalid' } });

/**
 * The checks of PUT /nodes/{id}/access after the node is resolved, in the
 * server's order: 403 below full, flags required, entries (unknown kind or
 * level, `none`, named twice, unknown principal), then onCut on a cut.
 * Returns the entries to store.
 */
export function checkUpdate(
	may: boolean,
	before: { inherit: boolean; chain: readonly MockNode[] },
	body: Partial<UpdateNodeAccessRequest>,
	find: (kind: string, id: number) => Principal | undefined
): AccessEntry[] {
	if (!may)
		throw new ApiError(403, 'forbidden', 'You need full control to change the permissions.');
	if (typeof body.inherit !== 'boolean' || typeof body.hidden !== 'boolean') {
		throw new ApiError(422, 'validation', 'Check the permissions.', {
			fields: { inherit: 'required' }
		});
	}
	const seen = new Set<string>();
	const entries: AccessEntry[] = [];
	for (const e of body.entries ?? []) {
		const k = `${e.principal.kind}:${e.principal.id}`;
		if (!(e.level in rank) || (e.level as EntryLevel) === 'none' || seen.has(k))
			throw invalidEntries();
		const p = find(e.principal.kind, e.principal.id);
		if (!p) throw invalidEntries();
		seen.add(k);
		entries.push({ principal: p, level: e.level });
	}
	const cutting = before.inherit && !body.inherit;
	if (cutting && body.onCut === 'copy')
		return copyInherited(entries, inheritedOf(before.chain).entries);
	if (cutting && body.onCut !== 'empty') {
		throw new ApiError(422, 'validation', 'Say what the folder keeps.', {
			fields: { onCut: 'required' }
		});
	}
	return entries;
}

/* ---- The demo world ---- */

export const MOCK_ACCESS_SPACE = { id: 10, name: 'Projets' } as const;
const team: MockSpace = { kind: 'shared' };
const demoGroups: Principal[] = [
	{ kind: 'group', id: 1, name: 'Équipe' },
	{ kind: 'group', id: 2, name: 'Compta' }
];
const rootNode: MockNode = {
	entries: [
		{ principal: demoGroups[0], level: 'write' },
		{ principal: demoGroups[1], level: 'read' }
	],
	inherit: true,
	hidden: false
};

function personOf(u: User): MockPerson {
	return { userId: u.id, groupIds: u.username === 'camille' ? [2] : [1], isAdmin: u.isAdmin };
}

export function mockAccess(context: MockTeamsContext): AccessApi {
	const nodes = new Map<string, MockNode>();
	const nodeOf = (id: string): MockNode =>
		nodes.get(id) ?? { entries: [], inherit: true, hidden: false };
	const chainOf = (id: string): MockNode[] => [nodeOf(id), rootNode];
	const people = (): Principal[] => [
		...demoGroups,
		...context
			.users()
			.filter((u) => !u.disabled)
			.map((u) => ({ kind: 'user' as const, id: u.id, name: u.username }))
	];
	const find = (kind: string, id: number) => people().find((p) => p.kind === kind && p.id === id);
	const step = (id: string, at: number) =>
		at === 0
			? { fromNodeId: id as string | null, fromName: id }
			: { fromNodeId: null, fromName: MOCK_ACCESS_SPACE.name };

	/** Resolves a node for the signed-in person: 404 when hidden from them or without any access. */
	function resolve(id: string): { me: MockPerson; chain: MockNode[] } {
		const me = personOf(context.signedIn());
		const chain = chainOf(id);
		if (!canSee(me, team, chain) || effective(me, team, chain) === 'none') {
			throw new ApiError(404, 'not_found', 'Not found.');
		}
		return { me, chain };
	}

	function view(id: string, me: MockPerson, chain: MockNode[]): NodeAccess {
		const level = effective(me, team, chain);
		if (!mayManage(me, team, chain)) {
			return { nodeId: id, spaceId: MOCK_ACCESS_SPACE.id, canChange: false, level };
		}
		const inherited = inheritedOf(chain);
		return {
			nodeId: id,
			spaceId: MOCK_ACCESS_SPACE.id,
			inherit: chain[0].inherit,
			hidden: chain[0].hidden,
			entries: chain[0].entries.map((e) => ({ ...e })),
			inherited: inherited.entries.map((e, i) => ({ ...e, ...step(id, inherited.at[i]) })),
			canChange: true,
			level,
			mounted: false
		};
	}

	return {
		async nodeAccess(id) {
			await context.delay();
			const { me, chain } = resolve(id);
			return view(id, me, chain);
		},
		async updateNodeAccess(id, body) {
			await context.delay();
			const { me, chain } = resolve(id);
			const entries = checkUpdate(
				mayManage(me, team, chain),
				{ inherit: chain[0].inherit, chain },
				body,
				find
			);
			nodes.set(id, { entries, inherit: body.inherit, hidden: body.hidden });
			const after = chainOf(id);
			if (!canSee(me, team, after) || effective(me, team, after) === 'none') {
				return {
					nodeId: id,
					spaceId: MOCK_ACCESS_SPACE.id,
					canChange: false,
					level: 'none'
				};
			}
			return view(id, me, after);
		},
		async explainAccess(id, userId): Promise<EffectiveAccess> {
			await context.delay();
			const { me, chain } = resolve(id);
			if (!mayManage(me, team, chain))
				throw new ApiError(403, 'forbidden', 'You need full control.');
			const user = context.users().find((u) => u.id === userId);
			if (!user) throw new ApiError(404, 'not_found', 'Not found.');
			const ex = explain(personOf(user), team, chain);
			const groupName = (g: number) => demoGroups.find((x) => x.id === g)?.name ?? '';
			return {
				userId,
				nodeId: id,
				level: ex.level,
				source:
					ex.source === 'entry' && ex.entry
						? { kind: 'entry', principal: ex.entry.principal, ...step(id, ex.at) }
						: ex.source === 'entry'
							? { kind: 'none' }
							: { kind: ex.source },
				stopsAt: ex.stopsAt === 0 ? { nodeId: id, name: id } : null,
				groups: ex.groups.map((g) => ({ id: g, name: groupName(g) })),
				hidden: ex.hidden
			};
		},
		async principals(q) {
			await context.delay();
			const me = personOf(context.signedIn());
			const hasFull = [rootNode, ...nodes.values()].some((n) =>
				n.entries.some((e) => e.level === 'full' && matches(me, e))
			);
			if (!me.isAdmin && !hasFull) {
				throw new ApiError(
					403,
					'forbidden',
					'You need full control on a folder to pick people.'
				);
			}
			if ([...q].length > 64) {
				throw new ApiError(422, 'validation', 'The search is too long.', {
					fields: { q: 'too_long' }
				});
			}
			const needle = q.toLowerCase();
			const match = (p: Principal) => p.name.toLowerCase().includes(needle);
			const byName = (a: Principal, b: Principal) =>
				a.name < b.name ? -1 : a.name > b.name ? 1 : 0;
			const all = people();
			return {
				principals: [
					...all.filter((p) => p.kind === 'group' && match(p)).sort(byName),
					...all.filter((p) => p.kind === 'user' && match(p)).sort(byName)
				].slice(0, 20)
			};
		},
		async userAccess(userId, spaceId) {
			await context.delay();
			context.admin();
			const user = context.users().find((u) => u.id === userId);
			if (!user) throw new ApiError(404, 'not_found', 'No such account.');
			const p = personOf(user);
			return {
				items: [
					{
						spaceId,
						nodeId: null,
						name: MOCK_ACCESS_SPACE.name,
						path: '/',
						level: effective(p, team, [rootNode])
					},
					...[...nodes.keys()].map((id) => ({
						spaceId,
						nodeId: id,
						name: id,
						path: `/${id}`,
						level: effective(p, team, chainOf(id))
					}))
				]
			};
		}
	};
}
