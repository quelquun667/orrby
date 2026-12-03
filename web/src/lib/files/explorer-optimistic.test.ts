import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import { createMockApi, MOCK_SETUP_CODE } from '#lib/api/mock.ts';
import type { Api, ChildrenResponse, FileNode } from '#lib/api/types.ts';
import { Explorer, rowKey } from './explorer.svelte.ts';
import { FilesStore, LEAVE_MS } from './files.svelte.ts';
import { SpacesStore } from './spaces.svelte.ts';
import { TrashStore } from './trash.svelte.ts';

/*
 * The changes of the explorer show at once and go back when the server
 * refuses; a refresh, a second change or a change of folder must not bring
 * an old state back on screen.
 */

interface Parked {
	run: () => void;
	fail: (error: unknown) => void;
}

/** An Api whose named calls wait until the test lets them through, or fails them. */
function steerable(inner: Api) {
	const holds = new Set<string>();
	const parked = new Map<string, Parked[]>();
	const calls: string[] = [];
	const api = new Proxy(inner, {
		get(target, name: string) {
			const value = target[name as keyof Api] as (...args: unknown[]) => Promise<unknown>;
			return (...args: unknown[]) => {
				calls.push(name);
				if (!holds.has(name)) return value.apply(target, args);
				return new Promise((resolve, reject) => {
					const queue = parked.get(name) ?? [];
					queue.push({
						run: () => value.apply(target, args).then(resolve, reject),
						fail: reject
					});
					parked.set(name, queue);
				});
			};
		}
	});
	return {
		api,
		calls,
		hold: (name: string) => void holds.add(name),
		/** Stops parking the calls of this name; the ones already parked wait for `release`. */
		free: (name: string) => void holds.delete(name),
		/** Lets the oldest parked call through. */
		release: (name: string) => parked.get(name)!.shift()!.run(),
		/** Makes the oldest parked call fail like a server error. */
		refuse: (name: string, error: unknown = new ApiError(500, 'internal', 'boom')) =>
			parked.get(name)!.shift()!.fail(error),
		count: (name: string) => calls.filter((c) => c === name).length
	};
}

function memoryStorage() {
	const data = new Map<string, string>();
	return {
		getItem: (key: string) => data.get(key) ?? null,
		setItem: (key: string, value: string) => void data.set(key, value)
	};
}

async function setup() {
	const mock = createMockApi({ storage: memoryStorage(), latencyMs: 0 });
	await mock.setup(MOCK_SETUP_CODE, {
		admin: { username: 'alex', password: 'correct-horse-9' },
		audience: 'personal',
		storage: { mode: 'managed', backend: 'local', mounts: [] }
	});
	const steer = steerable(mock);
	const files = new FilesStore([], () => 'en');
	const spaces = new SpacesStore(steer.api);
	let who = 1;
	const explorer = new Explorer(steer.api, files, spaces, () => who);
	return { ...steer, mock, files, spaces, explorer, signIn: (id: number) => (who = id) };
}

describe('optimistic changes', () => {
	let app: Awaited<ReturnType<typeof setup>>;
	const row = (name: string) => app.files.entries.find((e) => e.name === name);
	const idOf = (name: string) => row(name)!.id;
	const refusal = (name: string) => {
		// Lets the oldest parked call fail, once the explorer has made it.
		return vi.waitFor(() => app.refuse(name));
	};

	beforeEach(async () => {
		app = await setup();
		await app.explorer.open({});
	});
	afterEach(() => vi.useRealTimers());

	describe('the star', () => {
		it('shows at once, and goes back with the error when the server refuses', async () => {
			const id = idOf('budget-2026.xlsx');
			expect(row('budget-2026.xlsx')!.starred).toBeFalsy();
			app.hold('addFavorite');
			const done = app.explorer.setFavorite([id], true);
			const failed = expect(done).rejects.toMatchObject({ status: 500 });
			expect(row('budget-2026.xlsx')!.starred).toBe(true);
			await refusal('addFavorite');
			await failed;
			expect(row('budget-2026.xlsx')!.starred).toBeFalsy();
		});

		it('keeps the rows the server accepted when another is refused', async () => {
			const ok = idOf('budget-2026.xlsx');
			const other = idOf('notes-reunion.md');
			app.hold('addFavorite');
			const done = app.explorer.setFavorite([ok, other], true);
			const failed = expect(done).rejects.toMatchObject({ status: 500 });
			await vi.waitFor(() => expect(app.count('addFavorite')).toBe(2));
			app.release('addFavorite');
			app.refuse('addFavorite');
			await failed;
			expect(row('budget-2026.xlsx')!.starred).toBe(true);
			expect(row('notes-reunion.md')!.starred).toBeFalsy();
		});

		it('takes a row off the favorites list at once and puts it back when refused', async () => {
			const id = idOf('budget-2026.xlsx');
			await app.explorer.setFavorite([id], true);
			await app.explorer.open({ collection: 'favorites' });
			const before = app.files.entries.map((e) => e.id);
			expect(before).toContain(id);
			app.hold('removeFavorite');
			const failed = expect(app.explorer.setFavorite([id], false)).rejects.toBeInstanceOf(
				ApiError
			);
			expect(app.files.entries.map((e) => e.id)).not.toContain(id);
			await refusal('removeFavorite');
			await failed;
			expect(app.files.entries.map((e) => e.id)).toEqual(before);
			expect(row('budget-2026.xlsx')!.starred).toBe(true);
		});
	});

	describe('the star after a change of place', () => {
		it('shows a star accepted after the person went elsewhere', async () => {
			const id = idOf('notes-reunion.md');
			app.hold('addFavorite');
			const star = app.explorer.setFavorite([id], true);
			// The recent files come from the server before the star is accepted: without it.
			await app.explorer.open({ collection: 'recent' });
			expect(row('notes-reunion.md')?.starred).toBeFalsy();
			app.release('addFavorite');
			await star;
			expect(row('notes-reunion.md')?.starred).toBe(true);
		});

		it('keeps on screen a newer star of the row still on its way', async () => {
			const id = idOf('notes-reunion.md');
			app.hold('addFavorite');
			app.hold('removeFavorite');
			const star = app.explorer.setFavorite([id], true);
			await app.explorer.open({ collection: 'recent' });
			const unstar = app.explorer.setFavorite([id], false);
			expect(row('notes-reunion.md')?.starred).toBe(false);
			app.release('addFavorite');
			await star;
			expect(row('notes-reunion.md')?.starred).toBe(false);
			app.release('removeFavorite');
			await unstar;
			expect(row('notes-reunion.md')?.starred).toBe(false);
		});
	});

	describe('rename', () => {
		it('shows the new name at once (and its kind), and puts the old one back when refused', async () => {
			const id = idOf('budget-2026.xlsx');
			app.hold('updateNode');
			const failed = expect(app.explorer.rename(id, 'budget.pdf')).rejects.toBeInstanceOf(
				ApiError
			);
			expect(row('budget.pdf')).toMatchObject({ id, kind: 'pdf', format: 'PDF' });
			await refusal('updateNode');
			await failed;
			expect(row('budget-2026.xlsx')).toMatchObject({ id, kind: 'sheet', format: 'XLSX' });
			expect(row('budget.pdf')).toBeUndefined();
		});

		it('replaces only the row by the server version, with no new listing', async () => {
			const id = idOf('budget-2026.xlsx');
			const listings = app.count('listRoot');
			const others = app.files.entries.filter((e) => e.id !== id);
			await app.explorer.rename(id, 'budget.pdf');
			expect(app.count('listRoot')).toBe(listings);
			expect(app.files.entries.filter((e) => e.id !== id)).toEqual(others);
			expect(row('budget.pdf')!.modifiedAt).toBeInstanceOf(Date);
		});
	});

	describe('move', () => {
		it('takes the row out at once and puts it back where it was when refused', async () => {
			const id = idOf('notes-reunion.md');
			const order = app.files.entries.map((e) => e.id);
			app.files.select(id);
			app.hold('updateNode');
			const failed = expect(app.explorer.move(id, idOf('Projets'))).rejects.toBeInstanceOf(
				ApiError
			);
			expect(app.files.entries.some((e) => e.id === id)).toBe(false);
			await refusal('updateNode');
			await failed;
			expect(app.files.entries.map((e) => e.id)).toEqual(order);
			expect(app.files.selectedId).toBe(id);
		});

		it('adds the entry to the list kept for the destination, and removes it from the source', async () => {
			const id = idOf('notes-reunion.md');
			const projects = idOf('Projets');
			await app.explorer.open({ folderId: projects });
			await app.explorer.open({});
			await app.explorer.move(id, projects);
			const kept = app.explorer.cache.get(`:/${projects}`)!.view.entries;
			expect(kept.some((e) => e.id === id && e.parentId === projects)).toBe(true);
			expect(app.explorer.cache.get(':/')!.view.entries.some((e) => e.id === id)).toBe(false);
			// The destination shows it at once, with no skeleton.
			void app.explorer.open({ folderId: projects });
			expect(app.explorer.status).toBe('ready');
			expect(app.files.entries.some((e) => e.id === id)).toBe(true);
		});
	});

	describe('new folder', () => {
		it('shows a provisional row at once, then the real one, selected', async () => {
			app.hold('createFolder');
			const done = app.explorer.createFolder('Archives');
			const provisional = row('Archives')!;
			expect(provisional.kind).toBe('folder');
			expect(provisional.id).toMatch(/^provisional-/);
			app.release('createFolder');
			const node = await done;
			expect(app.files.entries.filter((e) => e.name === 'Archives')).toHaveLength(1);
			expect(row('Archives')!.id).toBe(node.id);
			expect(app.files.selectedId).toBe(node.id);
		});

		it('removes the provisional row when the server refuses', async () => {
			const count = app.files.entries.length;
			app.hold('createFolder');
			const failed = expect(app.explorer.createFolder('Archives')).rejects.toBeInstanceOf(
				ApiError
			);
			expect(app.files.entries).toHaveLength(count + 1);
			await refusal('createFolder');
			await failed;
			expect(app.files.entries).toHaveLength(count);
			expect(row('Archives')).toBeUndefined();
		});
	});

	describe("the key of a new folder's row", () => {
		it('keeps the provisional key while the place is on screen, and forgets it after', async () => {
			const node = await app.explorer.createFolder('Nouveau');
			expect(rowKey(node.id)).not.toBe(node.id);
			await app.explorer.open({ folderId: idOf('Projets') });
			expect(rowKey(node.id)).toBe(node.id);
		});
	});

	describe('trash and restore', () => {
		beforeEach(() => vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] }));

		it('puts the row back when the server refuses to trash it', async () => {
			const id = idOf('budget-2026.xlsx');
			app.hold('trashNode');
			const failed = expect(app.explorer.trash(id)).rejects.toBeInstanceOf(ApiError);
			vi.advanceTimersByTime(LEAVE_MS);
			expect(app.files.entries.some((e) => e.id === id)).toBe(false);
			await refusal('trashNode');
			await failed;
			expect(app.files.entries.some((e) => e.id === id)).toBe(true);
		});

		it('brings the row back at once on Undo, and takes it out again when the restore fails', async () => {
			const id = idOf('budget-2026.xlsx');
			const undo = (await app.explorer.trash(id))!;
			vi.advanceTimersByTime(LEAVE_MS);
			expect(app.files.entries.some((e) => e.id === id)).toBe(false);
			app.hold('restoreNode');
			const failed = expect(undo()).rejects.toBeInstanceOf(ApiError);
			// Before the server has answered.
			expect(app.files.entries.some((e) => e.id === id)).toBe(true);
			await refusal('restoreNode');
			await failed;
			vi.advanceTimersByTime(LEAVE_MS);
			expect(app.files.entries.some((e) => e.id === id)).toBe(false);
		});
	});

	describe('restoring from the trash page', () => {
		it('puts the item in the kept list of the folder it returns to, and has that list asked for again', async () => {
			const id = idOf('budget-2026.xlsx');
			await app.explorer.trash(id);
			// Leave the folder: its list is now only kept, not on screen.
			await app.explorer.open({ folderId: idOf('Projets') });
			expect(app.explorer.cache.get(':/')!.view.entries.some((e) => e.id === id)).toBe(false);
			const trashPage = new TrashStore(app.api, app.spaces, (node) =>
				app.explorer.restored(node)
			);
			await trashPage.load();
			await trashPage.restore(trashPage.items.find((item) => item.id === id)!.id);
			const kept = app.explorer.cache.get(':/')!;
			expect(kept.view.entries.some((e) => e.id === id)).toBe(true);
			expect(kept.fresh).toBe(false);
		});

		it('has the list of a restored folder asked for again, since its content came back with it', async () => {
			const folder = idOf('Projets');
			await app.explorer.open({ folderId: folder });
			await app.explorer.open({});
			expect(app.explorer.cache.get(`:/${folder}`)).not.toBeNull();
			// Fresh for now.
			expect(app.explorer.cache.isFresh(`:/${folder}`)).toBe(true);
			app.explorer.restored({
				...((await app.api.listRoot(app.explorer.space!.id)).children.find(
					(n) => n.id === folder
				)! as FileNode)
			});
			expect(app.explorer.cache.isFresh(`:/${folder}`)).toBe(false);
		});
	});

	describe('races', () => {
		it('a refresh that comes back before the answer does not bring the old name back', async () => {
			const id = idOf('budget-2026.xlsx');
			app.hold('updateNode');
			const done = app.explorer.rename(id, 'budget.pdf');
			// The scan's poll: the server has not applied the rename yet.
			await app.explorer.reload();
			expect(row('budget.pdf')).toBeDefined();
			expect(row('budget-2026.xlsx')).toBeUndefined();
			app.release('updateNode');
			await done;
			await vi.waitFor(() => expect(app.explorer.status).toBe('ready'));
			expect(row('budget.pdf')).toBeDefined();
			expect(row('budget-2026.xlsx')).toBeUndefined();
		});

		it('asks again once the change is done, so the refresh is not lost', async () => {
			const id = idOf('budget-2026.xlsx');
			app.hold('updateNode');
			const done = app.explorer.rename(id, 'budget.pdf');
			await app.explorer.reload();
			const listings = app.count('listRoot');
			app.release('updateNode');
			await done;
			await vi.waitFor(() => expect(app.count('listRoot')).toBe(listings + 1));
		});

		it('a refresh that was asked before the change and answers after it is dropped too', async () => {
			const id = idOf('budget-2026.xlsx');
			// The list is on its way while the change is made and finished.
			app.hold('listRoot');
			const refresh = app.explorer.reload();
			await app.explorer.rename(id, 'budget.pdf');
			app.free('listRoot');
			app.release('listRoot');
			await refresh;
			expect(row('budget.pdf')).toBeDefined();
			expect(row('budget-2026.xlsx')).toBeUndefined();
		});

		it('two changes on one row: the star stays when the rename answers', async () => {
			const id = idOf('budget-2026.xlsx');
			app.hold('addFavorite');
			const star = app.explorer.setFavorite([id], true);
			await app.explorer.rename(id, 'budget.pdf');
			// The server answered the rename before the star: it does not know it yet.
			expect(row('budget.pdf')!.starred).toBe(true);
			app.release('addFavorite');
			await star;
			expect(row('budget.pdf')).toMatchObject({ starred: true });
		});

		it('two changes on one row: a refused star leaves the new name alone', async () => {
			const id = idOf('budget-2026.xlsx');
			app.hold('addFavorite');
			const star = app.explorer.setFavorite([id], true);
			const failed = expect(star).rejects.toBeInstanceOf(ApiError);
			await app.explorer.rename(id, 'budget.pdf');
			await refusal('addFavorite');
			await failed;
			expect(row('budget.pdf')!.starred).toBeFalsy();
			expect(row('budget.pdf')).toBeDefined();
		});

		it('a rollback does not undo a newer change of the same field', async () => {
			const id = idOf('budget-2026.xlsx');
			app.hold('updateNode');
			const first = app.explorer.rename(id, 'b.xlsx');
			const failedFirst = expect(first).rejects.toBeInstanceOf(ApiError);
			const second = app.explorer.rename(id, 'c.xlsx');
			expect(row('c.xlsx')).toBeDefined();
			app.refuse('updateNode');
			await failedFirst;
			// The first failed, the second is still on its way: its name stays.
			expect(row('c.xlsx')).toBeDefined();
			app.release('updateNode');
			await second;
			expect(row('c.xlsx')).toBeDefined();
		});

		it('a refused newer change goes back to what the older refused one started from', async () => {
			const id = idOf('budget-2026.xlsx');
			app.hold('updateNode');
			const first = expect(app.explorer.rename(id, 'b.xlsx')).rejects.toBeInstanceOf(
				ApiError
			);
			const second = expect(app.explorer.rename(id, 'c.xlsx')).rejects.toBeInstanceOf(
				ApiError
			);
			app.refuse('updateNode');
			await first;
			app.refuse('updateNode');
			await second;
			expect(row('budget-2026.xlsx')).toBeDefined();
			expect(app.files.entries.filter((e) => e.id === id)).toHaveLength(1);
		});

		it('a refusal that comes after the person left the folder does not touch the new list', async () => {
			const id = idOf('notes-reunion.md');
			const projects = idOf('Projets');
			app.hold('updateNode');
			const failed = expect(app.explorer.move(id, projects)).rejects.toBeInstanceOf(ApiError);
			await app.explorer.open({ folderId: projects });
			const there = app.files.entries.map((e) => e.id);
			await refusal('updateNode');
			await failed;
			expect(app.files.entries.map((e) => e.id)).toEqual(there);
			expect(app.files.entries.some((e) => e.id === id)).toBe(false);
			// The list kept for the folder it was in is still the server's.
			expect(app.explorer.cache.get(':/')!.view.entries.some((e) => e.id === id)).toBe(true);
		});

		it('an answer that comes after the person left the folder updates the kept lists, not the new one', async () => {
			const id = idOf('notes-reunion.md');
			const projects = idOf('Projets');
			app.hold('updateNode');
			const done = app.explorer.rename(id, 'notes.md');
			await app.explorer.open({ folderId: projects });
			const there = app.files.entries.map((e) => e.id);
			app.release('updateNode');
			await done;
			expect(app.files.entries.map((e) => e.id)).toEqual(there);
			expect(
				app.explorer.cache.get(':/')!.view.entries.some((e) => e.name === 'notes.md')
			).toBe(true);
		});
	});

	describe('the cache of the lists seen', () => {
		it('opens a place already seen at once, with no skeleton, and refreshes it in the background', async () => {
			const projects = idOf('Projets');
			await app.explorer.open({ folderId: projects });
			await app.explorer.open({});
			// Not fresh any more: it is asked for again.
			app.explorer.cache.markStale(() => true);
			const listings = app.count('listFolder');
			const back = app.explorer.open({ folderId: projects });
			expect(app.explorer.status).toBe('ready');
			expect(app.explorer.title).toBe('Projets');
			expect(app.files.entries.length).toBeGreaterThan(0);
			await back;
			expect(app.count('listFolder')).toBe(listings + 1);
		});

		it('drops the answer for the place left when the next one opens fresh from the cache', async () => {
			const projects = idOf('Projets');
			const invoices = idOf('Factures');
			await app.explorer.open({ folderId: invoices });
			await app.explorer.open({});
			const kept = app.explorer.cache.get(`:/${invoices}`)!.view.entries;
			app.hold('listFolder');
			const first = app.explorer.open({ folderId: projects });
			await app.explorer.open({ folderId: invoices });
			app.release('listFolder');
			await first;
			expect(app.explorer.title).toBe('Factures');
			expect(row('facture-2026-03.pdf')).toBeDefined();
			expect(row('Maquettes')).toBeUndefined();
			expect(app.explorer.cache.get(`:/${invoices}`)!.view.entries).toBe(kept);
		});

		it('asks for nothing when the place is fresh', async () => {
			const projects = idOf('Projets');
			await app.explorer.open({ folderId: projects });
			await app.explorer.open({});
			const listings = app.count('listFolder');
			await app.explorer.open({ folderId: projects });
			expect(app.count('listFolder')).toBe(listings);
		});

		it('shows the skeleton at once for a place never seen', async () => {
			const open = app.explorer.open({ folderId: idOf('Projets') });
			expect(app.explorer.status).toBe('loading');
			expect(app.files.entries).toEqual([]);
			await open;
		});

		it('shows the error page when a place that was kept is gone', async () => {
			const projects = idOf('Projets');
			await app.explorer.open({ folderId: projects });
			await app.explorer.open({});
			app.explorer.cache.markStale(() => true);
			await app.mock.trashNode(projects);
			await app.explorer.open({ folderId: projects });
			expect(app.explorer.status).toBe('error');
			expect(app.explorer.failure).toBe('not_found');
			expect(app.explorer.cache.get(`:/${projects}`)).toBeNull();
		});

		it('leaves nothing of the place that is gone behind the error page', async () => {
			const projects = idOf('Projets');
			await app.explorer.open({ folderId: projects });
			await app.explorer.open({});
			// Fresh: it opens from the cache, and a row is picked before the server is asked.
			await app.explorer.open({ folderId: projects });
			app.files.select(idOf('Maquettes'));
			await app.mock.trashNode(projects);
			await app.explorer.reload();
			expect(app.explorer.status).toBe('error');
			expect(app.files.entries).toEqual([]);
			expect(app.files.selectedId).toBeNull();
			expect(app.explorer.space).toBeNull();
			expect(app.explorer.folder).toBeNull();
			expect(app.explorer.path).toEqual([]);
		});

		it('forgets everything when another person signs in', async () => {
			const projects = idOf('Projets');
			await app.explorer.open({ folderId: projects });
			app.signIn(2);
			const open = app.explorer.open({ folderId: projects });
			expect(app.explorer.status).toBe('loading');
			await open;
		});

		it('keeps the list as it is when the refresh finds nothing new', async () => {
			const before = app.files.entries;
			await app.explorer.reload();
			expect(app.files.entries).toBe(before);
		});

		it('marks a folder as out of date when something was added to it', async () => {
			const projects = idOf('Projets');
			await app.explorer.open({ folderId: projects });
			await app.explorer.open({});
			const space = app.explorer.space!.id;
			app.explorer.invalidate({ spaceId: space, parentId: projects });
			const listings = app.count('listFolder');
			await app.explorer.open({ folderId: projects });
			expect(app.count('listFolder')).toBe(listings + 1);
		});

		it('does not keep as fresh a place that was invalidated while it loaded', async () => {
			const projects = idOf('Projets');
			const space = app.explorer.space!.id;
			const before = await app.mock.listFolder(projects);
			let answer!: (response: ChildrenResponse) => void;
			vi.spyOn(app.mock, 'listFolder').mockImplementationOnce(
				() => new Promise<ChildrenResponse>((resolve) => (answer = resolve))
			);
			const open = app.explorer.open({ folderId: projects });
			// Still loading: the upload cannot tell it is on screen, it only invalidates.
			await app.mock.createFolder({ spaceId: space, parentId: projects, name: 'Arrived' });
			app.explorer.invalidate({ spaceId: space, parentId: projects });
			answer(before);
			await open;
			vi.restoreAllMocks();
			// The screen was reloaded by itself once the answer was in: no visit needed to see the file.
			expect(row('Arrived')).toBeDefined();
		});

		it('reloads the screen once when an upload ended while the place was loading', async () => {
			const projects = idOf('Projets');
			const space = app.explorer.space!.id;
			const before = await app.mock.listFolder(projects);
			let answer!: (response: ChildrenResponse) => void;
			vi.spyOn(app.mock, 'listFolder').mockImplementationOnce(
				() => new Promise<ChildrenResponse>((resolve) => (answer = resolve))
			);
			const listings = app.count('listFolder');
			const open = app.explorer.open({ folderId: projects });
			await app.mock.createFolder({ spaceId: space, parentId: projects, name: 'Arrived' });
			app.explorer.invalidate({ spaceId: space, parentId: projects });
			answer(before);
			await open;
			vi.restoreAllMocks();
			// The stale answer, then one more ask; and only one, whatever the invalidations.
			expect(app.count('listFolder')).toBe(listings + 2);
			expect(row('Arrived')).toBeDefined();
			expect(app.explorer.status).toBe('ready');
		});

		it('keeps as out of date a place invalidated again while its one reload was on its way', async () => {
			const projects = idOf('Projets');
			const space = app.explorer.space!.id;
			const target = { spaceId: space, parentId: projects };
			const before = await app.mock.listFolder(projects);
			let first!: (response: ChildrenResponse) => void;
			let second!: (response: ChildrenResponse) => void;
			vi.spyOn(app.mock, 'listFolder')
				.mockImplementationOnce(() => new Promise<ChildrenResponse>((r) => (first = r)))
				.mockImplementationOnce(() => new Promise<ChildrenResponse>((r) => (second = r)));
			const open = app.explorer.open({ folderId: projects });
			app.explorer.invalidate(target);
			first(before);
			await vi.waitFor(() => expect(second).toBeDefined());
			app.explorer.invalidate(target);
			second(before);
			await open;
			vi.restoreAllMocks();
			await app.explorer.open({});
			const listings = app.count('listFolder');
			await app.explorer.open({ folderId: projects });
			expect(app.count('listFolder')).toBe(listings + 1);
		});

		it('does not reload again by itself when nothing was invalidated while loading', async () => {
			const projects = idOf('Projets');
			const listings = app.count('listFolder');
			await app.explorer.open({ folderId: projects });
			expect(app.count('listFolder')).toBe(listings + 1);
		});

		it("is only ready once the entries are the new place's: never the old ones under the new place", async () => {
			const projects = idOf('Projets');
			app.hold('listFolder');
			const open = app.explorer.open({ folderId: projects });
			expect(app.explorer.status).toBe('loading');
			expect(app.files.entries).toEqual([]);
			app.release('listFolder');
			await open;
			expect(app.explorer.status).toBe('ready');
			expect(app.files.entries.every((e) => e.parentId === projects)).toBe(true);
		});

		it('opens a kept place ready with its own entries while the refresh is still on its way', async () => {
			const projects = idOf('Projets');
			await app.explorer.open({ folderId: projects });
			const kept = app.files.entries.map((e) => e.id);
			await app.explorer.open({});
			app.explorer.invalidate({ spaceId: app.explorer.space!.id, parentId: projects });
			app.hold('listFolder');
			const open = app.explorer.open({ folderId: projects });
			expect(app.explorer.status).toBe('ready');
			expect(app.files.entries.map((e) => e.id)).toEqual(kept);
			app.release('listFolder');
			await open;
			expect(app.explorer.status).toBe('ready');
		});

		it('goes from the error page to ready with the new entries on Retry, never before', async () => {
			const projects = idOf('Projets');
			app.hold('listFolder');
			const open = app.explorer.open({ folderId: projects });
			app.refuse('listFolder');
			await open;
			expect(app.explorer.status).toBe('error');
			expect(app.files.entries).toEqual([]);
			app.hold('listFolder');
			const retry = app.explorer.reload();
			expect(app.explorer.status).toBe('error');
			expect(app.files.entries).toEqual([]);
			app.release('listFolder');
			await retry;
			expect(app.explorer.status).toBe('ready');
			expect(app.files.entries.length).toBeGreaterThan(0);
			expect(app.files.entries.every((e) => e.parentId === projects)).toBe(true);
		});

		it('shows a folder renamed after it was fetched ahead under its new name', async () => {
			const projects = idOf('Projets');
			app.explorer.prefetch(projects);
			await vi.waitFor(() => expect(app.explorer.cache.get(`:/${projects}`)).not.toBeNull());
			await app.explorer.rename(projects, 'Projets 2026');
			await app.explorer.open({ folderId: projects });
			expect(app.explorer.title).toBe('Projets 2026');
			expect(app.explorer.path.at(-1)?.name).toBe('Projets 2026');
		});

		it('renames a folder in the trail of the places inside it, on screen and kept', async () => {
			const projects = idOf('Projets');
			await app.explorer.open({ folderId: projects });
			const mockups = idOf('Maquettes');
			await app.explorer.open({ folderId: mockups });
			await app.explorer.rename(projects, 'Projets 2026');
			expect(app.explorer.path.map((p) => p.name)).toEqual(['Projets 2026', 'Maquettes']);
			await app.explorer.open({});
			const listings = app.count('listFolder');
			await app.explorer.open({ folderId: mockups });
			// Fresh still: the kept trail was rewritten, nothing is asked.
			expect(app.count('listFolder')).toBe(listings);
			expect(app.explorer.path.map((p) => p.name)).toEqual(['Projets 2026', 'Maquettes']);
		});

		it('asks again for the places inside a moved folder', async () => {
			const projects = idOf('Projets');
			const invoices = idOf('Factures');
			await app.explorer.open({ folderId: projects });
			const mockups = idOf('Maquettes');
			await app.explorer.open({ folderId: mockups });
			await app.explorer.open({});
			await app.explorer.move(projects, invoices);
			const listings = app.count('listFolder');
			await app.explorer.open({ folderId: mockups });
			expect(app.count('listFolder')).toBe(listings + 1);
			expect(app.explorer.path.map((p) => p.name)).toEqual([
				'Factures',
				'Projets',
				'Maquettes'
			]);
		});

		it('shows the new trail when the folder on screen is inside the one moved', async () => {
			const projects = idOf('Projets');
			const invoices = idOf('Factures');
			await app.explorer.open({ folderId: projects });
			await app.explorer.open({ folderId: idOf('Maquettes') });
			await app.explorer.move(projects, invoices);
			await vi.waitFor(() =>
				expect(app.explorer.path.map((p) => p.name)).toEqual([
					'Factures',
					'Projets',
					'Maquettes'
				])
			);
		});

		it('forgets a trashed folder and the ones inside it, and opens it again after Undo', async () => {
			vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
			const projects = idOf('Projets');
			await app.explorer.open({ folderId: projects });
			const mockups = idOf('Maquettes');
			await app.explorer.open({ folderId: mockups });
			await app.explorer.open({});
			const undo = await app.explorer.trash(projects);
			expect(app.explorer.cache.get(`:/${projects}`)).toBeNull();
			expect(app.explorer.cache.get(`:/${mockups}`)).toBeNull();
			// Back: the folder is asked for, and the server says it is gone.
			await app.explorer.open({ folderId: projects });
			expect(app.explorer.status).toBe('error');
			await app.explorer.open({});
			await undo!();
			await app.explorer.open({ folderId: projects });
			expect(app.explorer.status).toBe('ready');
			expect(row('Maquettes')).toBeDefined();
		});

		it('takes a trashed row out of the kept lists', async () => {
			vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
			const projects = idOf('Projets');
			const id = idOf('notes-reunion.md');
			await app.explorer.open({ folderId: projects });
			await app.explorer.open({});
			await app.explorer.move(id, projects);
			await app.explorer.open({ folderId: projects });
			await app.explorer.trash(id);
			await app.explorer.open({});
			expect(
				app.explorer.cache.get(`:/${projects}`)!.view.entries.some((e) => e.id === id)
			).toBe(false);
		});
	});

	describe('prefetch', () => {
		it('asks for the folder once, and keeps it', async () => {
			const projects = idOf('Projets');
			app.hold('listFolder');
			const listings = app.count('listFolder');
			app.explorer.prefetch(projects);
			app.explorer.prefetch(projects);
			expect(app.count('listFolder')).toBe(listings + 1);
			app.release('listFolder');
			await vi.waitFor(() => expect(app.explorer.cache.get(`:/${projects}`)).not.toBeNull());
			// Fresh now: nothing more is asked, and opening it shows it at once.
			app.explorer.prefetch(projects);
			expect(app.count('listFolder')).toBe(listings + 1);
			const open = app.explorer.open({ folderId: projects });
			expect(app.explorer.status).toBe('ready');
			await open;
			expect(app.count('listFolder')).toBe(listings + 1);
		});

		it('asks for nothing about the folder on screen', async () => {
			const projects = idOf('Projets');
			await app.explorer.open({ folderId: projects });
			const listings = app.count('listFolder');
			app.explorer.prefetch(projects);
			expect(app.count('listFolder')).toBe(listings);
		});

		it('drops an answer made out of date by a change meanwhile', async () => {
			const projects = idOf('Projets');
			app.hold('listFolder');
			app.explorer.prefetch(projects);
			await app.explorer.rename(idOf('Vide'), 'Vide 2');
			app.release('listFolder');
			await vi.waitFor(() => expect(app.count('listFolder')).toBe(1));
			await new Promise((resolve) => setTimeout(resolve, 10));
			expect(app.explorer.cache.get(`:/${projects}`)).toBeNull();
		});

		it('does not keep as fresh an answer that predates an upload into the folder', async () => {
			const projects = idOf('Projets');
			const space = app.explorer.space!.id;
			// The server's answer is made before the file arrives, and reaches the explorer after.
			const before = await app.mock.listFolder(projects);
			let answer!: (response: ChildrenResponse) => void;
			vi.spyOn(app.mock, 'listFolder').mockImplementationOnce(
				() => new Promise<ChildrenResponse>((resolve) => (answer = resolve))
			);
			app.explorer.prefetch(projects);
			await app.mock.createFolder({ spaceId: space, parentId: projects, name: 'Arrived' });
			app.explorer.invalidate({ spaceId: space, parentId: projects });
			answer(before);
			await vi.waitFor(() => expect(app.explorer.cache.get(`:/${projects}`)).not.toBeNull());
			vi.restoreAllMocks();
			const listings = app.count('listFolder');
			await app.explorer.open({ folderId: projects });
			expect(app.count('listFolder')).toBe(listings + 1);
			expect(row('Arrived')).toBeDefined();
		});

		it('still takes the answer as out of date when its invalidation was pushed out by many others', async () => {
			const projects = idOf('Projets');
			const space = app.explorer.space!.id;
			const before = await app.mock.listFolder(projects);
			let answer!: (response: ChildrenResponse) => void;
			vi.spyOn(app.mock, 'listFolder').mockImplementationOnce(
				() => new Promise<ChildrenResponse>((resolve) => (answer = resolve))
			);
			app.explorer.prefetch(projects);
			app.explorer.invalidate({ spaceId: space, parentId: projects });
			for (let i = 0; i < 300; i++)
				app.explorer.invalidate({ spaceId: space, parentId: `x${i}` });
			answer(before);
			await vi.waitFor(() => expect(app.explorer.cache.get(`:/${projects}`)).not.toBeNull());
			vi.restoreAllMocks();
			const listings = app.count('listFolder');
			await app.explorer.open({ folderId: projects });
			expect(app.count('listFolder')).toBe(listings + 1);
		});

		it('says nothing when the folder cannot be listed', async () => {
			app.hold('listFolder');
			app.explorer.prefetch('nope');
			app.refuse('listFolder');
			await new Promise((resolve) => setTimeout(resolve, 10));
			expect(app.explorer.cache.get(':/nope')).toBeNull();
		});
	});
});
