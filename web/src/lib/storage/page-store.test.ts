import { describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import { createMockApi } from '#lib/api/mock.ts';
import type { Api } from '#lib/api/types.ts';
import { SpacesStore } from '#lib/files/spaces.svelte.ts';
import { groupKey } from './page-model.ts';
import { StoragePageStore } from './page.svelte.ts';

/*
 * The Storage page's store against the in-memory API (Alex's old archives):
 * what it loads, that a late answer never replaces a newer one, and that a
 * trash action reads everything again so the numbers follow.
 */
function mockApi(): Api {
	let saved: string | null = null;
	return createMockApi({
		latencyMs: 0,
		now: () => Date.parse('2026-11-18T12:00:00Z'),
		preset: 'ready',
		demoCleanup: true,
		storage: { getItem: () => saved, setItem: (_k, value) => (saved = value) }
	});
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 20));

/** The mock sets its demo up on the first call: one call first, so two calls at once do not race. */
async function make(api: Api = mockApi()) {
	await api.listSpaces();
	const spaces = new SpacesStore(api);
	return { api, spaces, store: new StoragePageStore(api, spaces) };
}

describe('StoragePageStore', () => {
	it('loads the report and the duplicates of the personal space', async () => {
		const { api, store } = await make();
		store.open();
		expect(store.status).toBe('loading');
		await settle();
		expect(store.status).toBe('ready');
		expect(store.report).toEqual(await api.storageReport());
		expect(store.groups).toEqual((await api.storageDuplicates()).groups);
		expect(store.duplicatesStatus).toBe('ready');
	});

	it('is in error when the first read fails, with the reason', async () => {
		const { api, store } = await make();
		vi.spyOn(api, 'storageReport').mockRejectedValue(
			new ApiError(503, 'space_offline', 'offline')
		);
		store.open();
		await settle();
		expect(store.status).toBe('error');
		expect(store.failure).toBe('space_offline');
	});

	it('keeps the numbers on screen when a look again fails', async () => {
		const { api, store } = await make();
		store.open();
		await settle();
		const before = store.report;
		vi.spyOn(api, 'storageReport').mockRejectedValue(new Error('network'));
		await store.refresh();
		expect(store.status).toBe('ready');
		expect(store.report).toBe(before);
		expect(store.refreshing).toBe(false);
	});

	it('shows only the newest answer when two arrive out of order', async () => {
		const { api, store } = await make();
		const real = await api.storageReport();
		const slow = { ...real, totalBytes: 111 };
		const fast = { ...real, totalBytes: 222 };
		const resolvers: ((value: typeof real) => void)[] = [];
		vi.spyOn(api, 'storageReport').mockImplementation(
			() => new Promise((resolve) => resolvers.push(resolve))
		);
		store.open(1);
		store.open(2);
		resolvers[1](fast);
		await settle();
		resolvers[0](slow);
		await settle();
		expect(store.report?.totalBytes).toBe(222);
	});

	it('goes down into a folder and back to the root', async () => {
		const { api, store } = await make();
		store.open();
		await settle();
		const archives = store.report!.folders[0];
		await store.goTo(archives.id);
		expect(store.folder).toEqual(await api.storageFolder(archives.id));
		await store.goTo(null);
		expect(store.folder).toBeNull();
	});

	it('asks the age again and replaces the report', async () => {
		const { api, store } = await make();
		store.open();
		await settle();
		await store.setOlderThan('5y');
		expect(store.olderThan).toBe('5y');
		expect(store.report?.old).toEqual((await api.storageReport({ olderThan: '5y' })).old);
	});

	it('trashes, reads again and the totals follow; the undo puts it all back', async () => {
		const { api, store } = await make();
		store.open();
		await settle();
		const before = store.report!;
		const file = before.biggestFiles[0];
		const outcome = await store.trash([file.id]);
		expect(outcome.trashed).toEqual([file.id]);
		expect(outcome.error).toBeNull();
		const after = store.report!;
		expect(after).toEqual(await api.storageReport());
		// The trash counts in the quota: the total stays, the file moves to the trash line.
		expect(after.totalBytes).toBe(before.totalBytes);
		const trash = (r: typeof before) => r.categories.find((c) => c.category === 'trash')!;
		expect(trash(after).bytes).toBe(trash(before).bytes + file.size);
		expect(after.biggestFiles.map((f) => f.id)).not.toContain(file.id);
		await outcome.undo();
		expect(store.report).toEqual(before);
	});

	it('trashes the others and reports the refusal when one file is refused', async () => {
		const { api, store } = await make();
		store.open();
		await settle();
		const [first, second] = store.report!.biggestFiles;
		const real = api.trashNode.bind(api);
		vi.spyOn(api, 'trashNode').mockImplementation((id) =>
			id === first.id ? Promise.reject(new ApiError(403, 'forbidden', 'no')) : real(id)
		);
		const outcome = await store.trash([first.id, second.id]);
		expect(outcome.trashed).toEqual([second.id]);
		expect(outcome.error).toBeInstanceOf(ApiError);
	});

	it('ticks copies, never all of a group, and trashes only the ticked ones', async () => {
		const { api, store } = await make();
		store.open();
		await settle();
		const group = store.groups[0];
		expect(group.copies.length).toBeGreaterThan(1);
		const [a, b] = group.copies;
		store.togglePick(group, a.id);
		// A group of two: the second copy is the one that stays.
		store.togglePick(group, b.id);
		expect(store.pickedIn(group)).toEqual([a.id]);
		store.keep(group, a.id);
		expect(store.pickedIn(group)).toEqual(
			group.copies.filter((c) => c.id !== a.id).map((c) => c.id)
		);
		const spy = vi.spyOn(api, 'trashNode');
		const outcome = await store.trashPicked(group);
		expect(spy).toHaveBeenCalledTimes(group.copies.length - 1);
		expect(spy).not.toHaveBeenCalledWith(a.id);
		expect(outcome.error).toBeNull();
		// The group has one copy left: it is no longer a group.
		expect(store.groups.map(groupKey)).not.toContain(groupKey(group));
		expect(store.picks).toEqual({});
	});
});
