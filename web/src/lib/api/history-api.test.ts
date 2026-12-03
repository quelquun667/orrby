import { describe, expect, it } from 'vitest';
import { ApiError, createHttpApi } from './client.ts';
import { createMockApi, MOCK_DEMO_PASSWORD } from './mock.ts';
import { DELETE_ERASES_VERSIONS } from './mock-history.ts';
import type { Api, HistoryChildren } from './types.ts';

/*
 * The version history contract (#201, #202): the client's paths, and the
 * mock's week of history on the demo space, with the rules written in
 * types.ts ("Version history").
 */

const NOW = Date.UTC(2026, 10, 19, 15, 30);
const DAY = 24 * 60 * 60;

function mock(): Api {
	let saved: string | null = null;
	return createMockApi({
		latencyMs: 0,
		preset: 'ready',
		now: () => NOW,
		storage: { getItem: () => saved, setItem: (_key, value) => (saved = value) }
	});
}

async function failure(promise: Promise<unknown>): Promise<ApiError> {
	try {
		await promise;
	} catch (error) {
		if (error instanceof ApiError) return error;
		throw error;
	}
	throw new Error('the call did not fail');
}

async function demo() {
	const api = mock();
	const { spaces } = await api.listSpaces();
	const space = spaces[0];
	const root = await api.listRoot(space.id);
	const byName = (name: string) => root.children.find((n) => n.name === name)!;
	return { api, space, byName };
}

const names = (listing: HistoryChildren) => listing.items.map((item) => item.name);

describe('client paths of the version history', () => {
	it('calls the routes of the contract under /addons/history', async () => {
		const calls: string[] = [];
		const api = createHttpApi(((url: string, init: RequestInit) => {
			calls.push(`${init.method} ${url}${init.body ? ` ${String(init.body)}` : ''}`);
			return Promise.resolve(new Response('{}', { status: 200 }));
		}) as typeof fetch);
		await api.historyChildren(3, null, 1763500000);
		await api.historyChildren(3, 'a b', 1763500000);
		await api.historyVersions('n1');
		await api.historyActivity(3, { folder: 'n2', from: 10, to: 20, limit: 50 });
		await api.historyActivity(3);
		await api.restoreVersion('n1', 'v42');
		await api.restoreToDate({ nodeId: 'n2', at: 1763500000, dryRun: true });
		await api.historyCount(['n1', 'n2']);
		await api.historyCountTrash();
		await api.historyUsage();
		expect(calls).toEqual([
			'GET /api/v1/addons/history/spaces/3/children?at=1763500000',
			'GET /api/v1/addons/history/nodes/a%20b/children?at=1763500000',
			'GET /api/v1/addons/history/nodes/n1/versions',
			'GET /api/v1/addons/history/spaces/3/activity?folder=n2&from=10&to=20&limit=50',
			'GET /api/v1/addons/history/spaces/3/activity',
			'POST /api/v1/addons/history/nodes/n1/versions/v42/restore',
			'POST /api/v1/addons/history/restore {"nodeId":"n2","at":1763500000,"dryRun":true}',
			'POST /api/v1/addons/history/count {"nodeIds":["n1","n2"]}',
			'POST /api/v1/addons/history/count {"trash":true}',
			'GET /api/v1/addons/history/usage'
		]);
		expect(api.historyVersionUrl('n1', 'v7')).toBe(
			'/api/v1/addons/history/nodes/n1/versions/v7/content'
		);
		expect(api.historyVersionUrl('n1', 'v7', true)).toBe(
			'/api/v1/addons/history/nodes/n1/versions/v7/download'
		);
	});

	it('reads the floor of a before_floor answer', async () => {
		const api = createHttpApi((() =>
			Promise.resolve(
				new Response(
					JSON.stringify({
						error: { code: 'before_floor', message: 'x', floor: 1762900000 }
					}),
					{ status: 422 }
				)
			)) as typeof fetch);
		const error = await failure(api.historyChildren(1, null, 1));
		expect(error.code).toBe('before_floor');
		expect(error.floor).toBe(1762900000);
	});
});

describe('the mock history of the demo space', () => {
	it('rebuilds the root a week ago, with what became of each item', async () => {
		const { api, space } = await demo();
		const now = await api.historyChildren(space.id, null, NOW / 1000 + 3600);
		expect(now.at).toBe(NOW / 1000);
		expect(now.addedSince).toEqual([]);
		const floor = now.floor;
		expect(floor).toBeLessThanOrEqual(NOW / 1000 - 7 * DAY + 3600);

		const before = await api.historyChildren(space.id, null, floor);
		expect(names(before)).toContain('compte-rendu-reunion.md');
		expect(names(before)).toContain('planning-2026.xlsx');
		expect(names(before)).toContain('Anciennes captures');
		const item = (name: string) => before.items.find((i) => i.name === name)!;
		expect(item('compte-rendu-reunion.md')).toMatchObject({
			now: 'renamed',
			nowName: 'notes-reunion.md'
		});
		expect(item('planning-2026.xlsx')).toMatchObject({ now: 'moved', restorable: true });
		expect(item('budget-2026.xlsx').now).toBe('content');
		expect(item('Anciennes captures')).toMatchObject({ now: 'gone', restorable: true });
		expect(before.addedSince.length).toBeGreaterThan(0);

		const shots = await failure(api.historyChildren(space.id, null, floor - 1));
		expect(shots.status).toBe(422);
		expect(shots.code).toBe('before_floor');
		expect(shots.floor).toBe(floor);
	});

	it('lists the versions of a file changed three times, newest first', async () => {
		const { api, byName } = await demo();
		const { versions } = await api.historyVersions(byName('budget-2026.xlsx').id);
		expect(versions).toHaveLength(4);
		expect(versions[0]).toMatchObject({ current: true, until: null, available: true });
		expect(versions[0].by?.name).toBe('alex');
		expect(versions.slice(1).every((v) => !v.current && v.until !== null)).toBe(true);
		expect(versions.map((v) => v.at)).toEqual(
			versions.map((v) => v.at).toSorted((a, b) => b - a)
		);

		const report = await api.historyVersions(byName('rapport-annuel-2026.pdf').id);
		expect(report.versions.map((v) => v.available)).toEqual([true, false]);
		const gone = await failure(
			api.restoreVersion(byName('rapport-annuel-2026.pdf').id, report.versions[1].id)
		);
		expect(gone.status).toBe(410);
		expect(gone.code).toBe('version_gone');

		const folder = await failure(api.historyVersions(byName('Factures').id));
		expect(folder.status).toBe(404);
	});

	it('restores an old version: the file keeps its id and gets the old size', async () => {
		const { api, byName } = await demo();
		const budget = byName('budget-2026.xlsx');
		const { versions } = await api.historyVersions(budget.id);
		const { node } = await api.restoreVersion(budget.id, versions[2].id);
		expect(node).toMatchObject({ id: budget.id, size: versions[2].size });
		const after = await api.historyVersions(budget.id);
		expect(after.versions).toHaveLength(5);
		expect(after.versions[0]).toMatchObject({ current: true, sha256: versions[2].sha256 });
	});

	it('marks the instants the root changed, oldest first', async () => {
		const { api, space } = await demo();
		const activity = await api.historyActivity(space.id);
		expect(activity.more).toBe(false);
		expect(activity.changes.length).toBeGreaterThan(5);
		const ats = activity.changes.map((c) => c.at);
		expect(ats).toEqual(ats.toSorted((a, b) => a - b));
		expect(ats.every((at) => at >= activity.floor && at <= NOW / 1000)).toBe(true);
		const cut = await api.historyActivity(space.id, { limit: 2 });
		expect(cut).toMatchObject({ more: true, changes: activity.changes.slice(0, 2) });
	});

	it('plans a restore of the root, then applies it', async () => {
		const { api, space } = await demo();
		const { floor } = await api.historyActivity(space.id);
		const request = { spaceId: space.id, at: floor, dryRun: true };
		const { plan, node } = await api.restoreToDate(request);
		expect(node).toBeUndefined();
		expect(plan.restored).toBeGreaterThan(0); // Anciennes captures, ancien-devis.pdf
		expect(plan.moved).toBeGreaterThan(0); // the renamed and the moved file
		expect(plan.changed).toBeGreaterThan(0); // budget-2026.xlsx
		expect(plan.trashed).toBeGreaterThan(0); // created since
		const skipped = plan.skipped.map((s) => s.name);
		if (DELETE_ERASES_VERSIONS) expect(skipped).toContain('capture-01.png');

		const done = await api.restoreToDate({
			...request,
			dryRun: false,
			expect: plan.fingerprint
		});
		expect(done.plan).toEqual(plan);
		const root = await api.listRoot(space.id);
		const rootNames = root.children.map((n) => n.name);
		expect(rootNames).toContain('compte-rendu-reunion.md');
		expect(rootNames).toContain('Anciennes captures');
		expect(rootNames).toContain('planning-2026.xlsx');

		// The restore is in the history too: going back to now changes nothing more.
		const again = await api.restoreToDate(request);
		expect(again.plan).toMatchObject({
			restored: 0,
			changed: 0,
			moved: 0,
			trashed: 0,
			broughtBack: 0
		});
	});

	it('counts the old versions a deletion for good would erase, and the room they take', async () => {
		const { api, byName } = await demo();
		const budget = byName('budget-2026.xlsx');
		const { versions } = await api.historyVersions(budget.id);
		const old = versions.filter((v) => !v.current && v.available);
		expect(await api.historyCount([budget.id])).toEqual({
			versions: old.length,
			bytes: old.reduce((sum, v) => sum + v.size, 0)
		});
		const usage = await api.historyUsage();
		const own = usage.spaces.find((s) => s.spaceId === budget.spaceId)!;
		expect(own.versions).toBeGreaterThanOrEqual(old.length);
		const error = await failure(api.historyCount([]));
		expect(error.code).toBe('validation');
	});

	it('refuses a request without exactly one target', async () => {
		const { api, space } = await demo();
		const error = await failure(api.restoreToDate({ at: NOW / 1000, dryRun: true }));
		expect(error.code).toBe('validation');
		const both = await failure(
			api.restoreToDate({ spaceId: space.id, nodeId: 'n1', at: NOW / 1000, dryRun: true })
		);
		expect(both.code).toBe('validation');
	});
});

/*
 * The rule behind every answer: nothing the caller could not reach today by
 * browsing. The mock has no access entries; `historyHidden` stands for them.
 */
describe('the mock history tells nothing out of reach', () => {
	function hiding() {
		const hidden = new Set<string>();
		const clock = { ms: NOW };
		let saved: string | null = null;
		const api = createMockApi({
			latencyMs: 0,
			preset: 'ready',
			now: () => clock.ms,
			historyHidden: hidden,
			storage: { getItem: () => saved, setItem: (_key, value) => (saved = value) }
		});
		return { api, hidden, clock };
	}

	it('shows only the bytes of the others to an administrator, and only their own to anyone else', async () => {
		const { api } = hiding();
		const me = (await api.me()).user;
		const admin = await api.historyUsage();
		expect(admin.unquotedBytes).not.toBeNull();
		expect(admin.unquotedMaxBytes).not.toBeNull();
		expect(admin.spaces.find((s) => s.spaceId === me.id)?.versions).not.toBeNull();
		const others = admin.spaces.filter((s) => s.spaceId !== me.id);
		expect(others.length).toBeGreaterThan(0);
		for (const line of others) expect(line).toMatchObject({ versions: null, floor: null });

		await api.logout();
		await api.login({ username: 'camille', password: MOCK_DEMO_PASSWORD, remember: false });
		const camille = (await api.me()).user;
		const usage = await api.historyUsage();
		expect(usage.spaces.map((s) => s.spaceId)).toEqual([camille.id]);
		expect(usage).toMatchObject({ unquotedBytes: null, unquotedMaxBytes: null });
	});

	it('says elsewhere, with no name, for an item out of reach today', async () => {
		const { api, hidden } = hiding();
		const space = (await api.listSpaces()).spaces[0];
		const { floor } = await api.historyActivity(space.id);
		// planning-2026.xlsx was at the root at the floor and is in a folder now.
		const before = await api.historyChildren(space.id, null, floor);
		const planning = before.items.find((i) => i.name === 'planning-2026.xlsx')!;
		expect(planning).toMatchObject({ now: 'moved', nowName: 'planning-2026.xlsx' });
		const parentId = (await api.getNode(planning.id)).node.parentId!;
		hidden.add(parentId);
		const after = await api.historyChildren(space.id, null, floor);
		const item = after.items.find((i) => i.id === planning.id)!;
		expect(item).toMatchObject({ now: 'elsewhere', thumbnail: 'none' });
		expect(item.nowName).toBeUndefined();
		expect(after.addedSince).not.toContain(parentId);
		expect((await failure(api.historyVersions(planning.id))).status).toBe(404);
	});

	it('leaves out of a path the folders the caller may not see then', async () => {
		const { api, hidden, clock } = hiding();
		const space = (await api.listSpaces()).spaces[0];
		await api.historyActivity(space.id);
		clock.ms += 60_000;
		const h = (await api.createFolder({ spaceId: space.id, parentId: null, name: 'H' })).node;
		const f = (await api.createFolder({ spaceId: space.id, parentId: h.id, name: 'F' })).node;
		await api.historyActivity(space.id);
		const then = clock.ms / 1000;
		clock.ms += 60_000;
		await api.updateNode(f.id, { parentId: null });
		const shown = await api.historyChildren(space.id, f.id, then);
		expect(shown.path).toEqual([{ id: h.id, name: 'H' }]);
		hidden.add(h.id);
		const hiddenPath = await api.historyChildren(space.id, f.id, then);
		expect(hiddenPath.path).toEqual([]);
		// Nor can its timeline be asked.
		const activity = await failure(api.historyActivity(space.id, { folder: h.id }));
		expect(activity.status).toBe(404);
	});

	it('answers 404 before anything about the history, and validation before 404', async () => {
		const { api, hidden } = hiding();
		const space = (await api.listSpaces()).spaces[0];
		const root = await api.listRoot(space.id);
		const byName = (name: string) => root.children.find((n) => n.name === name)!;
		// An unknown node with a date before the floor: 404, not before_floor.
		const unknown = await failure(api.restoreToDate({ nodeId: 'nope', at: 1, dryRun: true }));
		expect(unknown.status).toBe(404);
		const invoices = byName('Factures');
		hidden.add(invoices.id);
		expect((await failure(api.historyChildren(space.id, invoices.id, 1))).status).toBe(404);
		const restore = await failure(
			api.restoreToDate({ nodeId: invoices.id, at: 1, dryRun: true })
		);
		expect(restore.status).toBe(404);
		// A version id of another file names nothing there, and shows no row number.
		const budget = await api.historyVersions(byName('budget-2026.xlsx').id);
		const other = await failure(
			api.restoreVersion(byName('rapport-annuel-2026.pdf').id, budget.versions[1].id)
		);
		expect(other.status).toBe(404);
		expect(budget.versions.every((v) => !/^\d+$/.test(v.id))).toBe(true);
		// A malformed date is 422 validation, even for a node that does not exist.
		const malformed = await failure(api.restoreToDate({ nodeId: 'nope', at: 0, dryRun: true }));
		expect(malformed.code).toBe('validation');
		expect((await failure(api.historyChildren(space.id, null, 1.5))).code).toBe('validation');
		// The timeline starts at the floor without error; to before from is refused.
		const early = await api.historyActivity(space.id, { from: 1 });
		expect(early.changes.every((c) => c.at >= early.floor)).toBe(true);
		const backwards = await failure(api.historyActivity(space.id, { from: 20, to: 10 }));
		expect(backwards.code).toBe('validation');
		expect((await failure(api.historyActivity(space.id, { limit: 0 }))).code).toBe(
			'validation'
		);
	});

	it('refuses an empty count, counts the whole trash, and skips what is out of reach', async () => {
		const { api, hidden } = hiding();
		const space = (await api.listSpaces()).spaces[0];
		const root = await api.listRoot(space.id);
		const budget = root.children.find((n) => n.name === 'budget-2026.xlsx')!;
		expect((await failure(api.historyCount([]))).code).toBe('validation');
		const own = await api.historyCount([budget.id]);
		expect(own.versions).toBeGreaterThan(0);
		expect(await api.historyCount([budget.id, 'nope'])).toEqual(own);
		const before = await api.historyCountTrash();
		await api.trashNode(budget.id);
		const trash = await api.historyCountTrash();
		expect(trash.versions).toBe(before.versions + own.versions);
		hidden.add(budget.id);
		expect(await api.historyCount([budget.id])).toEqual({ versions: 0, bytes: 0 });
	});

	it('applies a restore only with the fingerprint of an unchanged plan', async () => {
		const { api, clock } = hiding();
		const space = (await api.listSpaces()).spaces[0];
		const { floor } = await api.historyActivity(space.id);
		const request = { spaceId: space.id, at: floor, dryRun: true };
		const { plan } = await api.restoreToDate(request);
		expect(plan.fingerprint).toMatch(/^p[0-9a-f]+$/);
		const missing = await failure(api.restoreToDate({ ...request, dryRun: false }));
		expect(missing.code).toBe('validation');
		clock.ms += 60_000;
		await api.createFolder({ spaceId: space.id, parentId: null, name: 'Nouveau' });
		const changed = await failure(
			api.restoreToDate({ ...request, dryRun: false, expect: plan.fingerprint })
		);
		expect(changed).toMatchObject({ status: 409, code: 'plan_changed' });
	});
});

describe('what the screens need of a restore and of the past', () => {
	it('gives the instant of the change a restore made, for "Undo"', async () => {
		const { api, space, byName } = await demo();
		const budget = byName('budget-2026.xlsx');
		const { versions } = await api.historyVersions(budget.id);
		const old = await api.restoreVersion(budget.id, versions[2].id);
		expect(old.at).toBe(NOW / 1000);
		const current = await api.historyVersions(budget.id);
		expect((await api.restoreVersion(budget.id, current.versions[0].id)).at).toBeNull();

		const { floor } = await api.historyActivity(space.id);
		const request = { spaceId: space.id, at: floor, dryRun: true };
		const dry = await api.restoreToDate(request);
		expect(dry.at).toBeUndefined();
		const done = await api.restoreToDate({
			...request,
			dryRun: false,
			expect: dry.plan.fingerprint
		});
		expect(done.at).toBe(NOW / 1000);
	});

	it('dates each item of the past no later than the instant shown', async () => {
		const { api, space } = await demo();
		const { floor } = await api.historyActivity(space.id);
		const before = await api.historyChildren(space.id, null, floor);
		expect(before.items.length).toBeGreaterThan(0);
		for (const item of before.items) {
			expect(Date.parse(item.modifiedAt) / 1000).toBeLessThanOrEqual(floor);
			expect(Date.parse(item.createdAt) / 1000).toBeLessThanOrEqual(floor);
		}
	});
});

describe('the demo as first loaded', () => {
	it('keeps the history of the personal space before any other call made the v0.2 state', async () => {
		// Nothing but the space list: no listing, no add-on call has created the v0.2 state yet.
		const { spaces } = await mock().listSpaces();
		expect(spaces[0]).toMatchObject({ kind: 'personal', history: true });
	});

	it('holds a trashed file with old versions, so that "Empty trash" has something to say', async () => {
		const api = mock();
		const trash = await api.historyCountTrash();
		expect(trash.versions).toBeGreaterThan(0);
		expect(trash.bytes).toBeGreaterThan(0);
		const quote = (await api.listTrash()).items.find((i) => i.name === 'ancien-devis.pdf')!;
		expect((await api.historyCount([quote.id])).versions).toBeGreaterThan(0);
	});

	it('dates the current version as the file is dated in the tree', async () => {
		const { api, space, byName } = await demo();
		for (const name of ['budget-2026.xlsx', 'rapport-annuel-2026.pdf']) {
			const file = byName(name);
			const { versions } = await api.historyVersions(file.id);
			const current = versions.find((v) => v.current)!;
			expect(current.at).toBe(Math.floor(Date.parse(file.modifiedAt!) / 1000));
		}
		expect(space.history).toBe(true);
	});
});
