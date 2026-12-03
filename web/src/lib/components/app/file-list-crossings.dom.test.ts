import { flushSync, mount, tick, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { FileNode, Space } from '#lib/api/types.ts';
import { prefetchOnAim } from '#lib/files/aim.ts';
import { explorer, files, isProvisional } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import * as m from '#lib/paraglide/messages.js';
import { shell } from '#lib/shell/shell.svelte.ts';
import FileList from './FileList.svelte';

/*
 * Where the long list (#174) meets the changes shown at once (#174 too): the
 * row of a new folder, the one context menu on a far row, the prefetch heard
 * on rows drawn late, and the arrow keys shared with the shell.
 */

vi.mock('$app/state', () => ({
	page: { route: { id: '/(app)/files/[id]' }, url: new URL('http://localhost/') }
}));

const personal = { id: 1, kind: 'personal', name: 'Alex' } as unknown as Space;
const id = (n: number) => `item-${String(n).padStart(4, '0')}`;

function entry(n: number, kind: FileEntry['kind']): FileEntry {
	return {
		id: id(n),
		spaceId: 1,
		parentId: null,
		mime: kind === 'folder' ? '' : 'text/plain',
		thumbnail: 'none',
		kind,
		name: kind === 'folder' ? id(n) : `${id(n)}.txt`,
		bytes: 1,
		format: kind === 'folder' ? '' : 'TXT',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	};
}

/** 1000 rows in name order, the first 700 of them folders. */
const long = () => Array.from({ length: 1000 }, (_, n) => entry(n, n < 700 ? 'folder' : 'doc'));

function folderNode(nodeId: string, name: string): FileNode {
	return {
		id: nodeId,
		spaceId: 1,
		parentId: null,
		name,
		isDir: true,
		size: 0,
		mime: '',
		thumbnail: 'none',
		createdAt: new Date(0).toISOString(),
		modifiedAt: new Date(0).toISOString()
	} as unknown as FileNode;
}

/** A promise the test settles when it wants. */
function held<T>() {
	let resolve!: (value: T) => void;
	let reject!: (reason: unknown) => void;
	const promise = new Promise<T>((yes, no) => {
		resolve = yes;
		reject = no;
	});
	return { promise, resolve, reject };
}

let instances: object[] = [];
let ul: HTMLElement;

function render(list: FileEntry[]) {
	files.setEntries(list);
	instances.push(mount(FileList, { target: document.body }));
	flushSync();
	ul = document.querySelector('ul') as HTMLElement;
}

const row = (entryId: string) =>
	document.querySelector<HTMLElement>(`[data-file-row][data-entry-id="${entryId}"]`);
const menuItem = (label: string) =>
	[...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((item) =>
		item.textContent?.includes(label)
	);

function scrollTo(top: number) {
	ul.getBoundingClientRect = () => DOMRect.fromRect({ x: 0, y: -top, width: 800, height: 0 });
	window.dispatchEvent(new Event('scroll'));
	flushSync();
}

function rightClick(target: Element) {
	target.dispatchEvent(
		new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 5, clientY: 5 })
	);
	flushSync();
}

/** Lets the menu finish opening or closing. */
async function settle() {
	await tick();
	await new Promise((resolve) => setTimeout(resolve, 30));
	flushSync();
}

function key(name: string) {
	const event = new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true });
	(document.activeElement ?? document.body).dispatchEvent(event);
	return event;
}

beforeEach(() => {
	vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => {
		callback(0);
		return 1;
	});
	explorer.space = personal;
	explorer.access = 'write';
	explorer.status = 'ready';
	explorer.nextCursor = null;
	files.query = '';
	files.select(null);
	shell.setView('list');
	shell.dialog = null;
});

afterEach(() => {
	for (const instance of instances) void unmount(instance);
	instances = [];
	document.body.innerHTML = '';
	files.setEntries([]);
	files.leavingIds.clear();
	shell.dialog = null;
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe('a new folder in a long list', () => {
	it('is drawn, picked and brought on screen at once, then becomes the real row, keeping selection and focus', async () => {
		const scroll = vi.spyOn(Element.prototype, 'scrollIntoView');
		const answer = held<{ node: FileNode }>();
		vi.spyOn(explorer.api, 'createFolder').mockReturnValue(answer.promise);
		render(long());
		// Sorted among the folders, far below the screen.
		const done = explorer.createFolder('item-0650b');
		flushSync();
		const provisionalId = files.selectedId!;
		expect(isProvisional(provisionalId)).toBe(true);
		const drawn = row(provisionalId)!;
		expect(drawn).not.toBeNull();
		expect(drawn.getAttribute('aria-pressed')).toBe('true');
		expect(drawn.closest('li')!.getAttribute('aria-posinset')).toBe('652');
		await tick();
		expect(scroll.mock.contexts).toContain(drawn);

		drawn.focus();
		answer.resolve({ node: folderNode('real-0650b', 'item-0650b') });
		await done;
		flushSync();
		expect(files.selectedId).toBe('real-0650b');
		expect(row(provisionalId)).toBeNull();
		// The same element, now the real row: the focus never left it.
		expect(row('real-0650b')).toBe(drawn);
		expect(document.activeElement).toBe(drawn);
	});

	it('takes nothing from a row picked meanwhile', async () => {
		const answer = held<{ node: FileNode }>();
		vi.spyOn(explorer.api, 'createFolder').mockReturnValue(answer.promise);
		render(long());
		const done = explorer.createFolder('item-0650b');
		files.select(id(3));
		answer.resolve({ node: folderNode('real-0650b', 'item-0650b') });
		await done;
		expect(files.selectedId).toBe(id(3));
	});

	it('is not acted on before the server made it', async () => {
		const answer = held<{ node: FileNode }>();
		vi.spyOn(explorer.api, 'createFolder').mockReturnValue(answer.promise);
		const updates = vi.spyOn(explorer.api, 'updateNode');
		const trashes = vi.spyOn(explorer.api, 'trashNode');
		const stars = vi.spyOn(explorer.api, 'addFavorite');
		const lists = vi.spyOn(explorer.api, 'listFolder');
		render(long());
		const done = explorer.createFolder('item-0650b');
		flushSync();
		const provisionalId = files.selectedId!;
		await explorer.rename(provisionalId, 'other');
		await explorer.move(provisionalId, id(1));
		expect(await explorer.trash(provisionalId)).toBeNull();
		await explorer.setFavorite([provisionalId], true);
		explorer.prefetch(provisionalId);
		rightClick(row(provisionalId)!);
		expect(document.querySelector('[role="menu"]')).toBeNull();
		expect(updates).not.toHaveBeenCalled();
		expect(trashes).not.toHaveBeenCalled();
		expect(stars).not.toHaveBeenCalled();
		expect(lists).not.toHaveBeenCalled();
		answer.resolve({ node: folderNode('real-0650b', 'item-0650b') });
		await done;
	});
});

describe('the one menu on a row far from the top', () => {
	it('stars at once, and shows the new star when opened again', async () => {
		const answer = held<void>();
		vi.spyOn(explorer.api, 'addFavorite').mockReturnValue(answer.promise as never);
		render(long());
		scrollTo(40000);
		rightClick(row(id(810))!);
		await settle();
		menuItem(m.favorites_add())!.click();
		flushSync();
		// Before the server answers.
		expect(files.entries.find((e) => e.id === id(810))!.starred).toBe(true);
		await settle();
		rightClick(row(id(810))!);
		await settle();
		expect(menuItem(m.favorites_remove())).toBeDefined();
		answer.resolve();
	});

	it('opens the name dialog for its row, and trashes its row at once', async () => {
		vi.spyOn(explorer.api, 'trashNode').mockReturnValue(new Promise(() => {}));
		render(long());
		scrollTo(40000);
		rightClick(row(id(805))!);
		await settle();
		menuItem(m.action_rename())!.click();
		flushSync();
		expect(shell.dialog).toEqual({ kind: 'rename', id: id(805) });
		shell.dialog = null;
		await settle();
		rightClick(row(id(806))!);
		await settle();
		menuItem(m.action_trash())!.click();
		flushSync();
		expect(files.leavingIds.has(id(806))).toBe(true);
	});

	it('shows a change made to its row while it is open', async () => {
		render(long());
		scrollTo(40000);
		rightClick(row(id(815))!);
		await settle();
		expect(menuItem(m.favorites_add())).toBeDefined();
		// Starred meanwhile (another action, a refresh of the folder).
		files.setEntries(
			files.entries.map((e) => (e.id === id(815) ? { ...e, starred: true } : e))
		);
		flushSync();
		expect(menuItem(m.favorites_remove())).toBeDefined();
		expect(menuItem(m.favorites_add())).toBeUndefined();
	});

	it('closes when its row leaves the list while it is open', async () => {
		render(long());
		scrollTo(40000);
		rightClick(row(id(820))!);
		await settle();
		expect(document.querySelector('[role="menu"]')).not.toBeNull();
		files.setEntries(files.entries.filter((e) => e.id !== id(820)));
		flushSync();
		await settle();
		expect(document.querySelector('[role="menu"]')).toBeNull();
	});
});

describe('the prefetch on a long list', () => {
	it('hears the folder rows drawn after a scroll, by pointer and by focus', async () => {
		const prefetch = vi.spyOn(explorer, 'prefetch').mockImplementation(() => {});
		render(long());
		const stop = prefetchOnAim(document.body);
		try {
			scrollTo(30000);
			const far = row(id(610))!;
			expect(far).not.toBeNull();
			far.dispatchEvent(
				new PointerEvent('pointerover', { bubbles: true, pointerType: 'touch' })
			);
			await new Promise((resolve) => setTimeout(resolve, 10));
			expect(prefetch).toHaveBeenCalledWith(id(610));
			row(id(611))!.focus();
			await new Promise((resolve) => setTimeout(resolve, 120));
			expect(prefetch).toHaveBeenCalledWith(id(611));
		} finally {
			stop();
		}
	});
});

describe('the arrow keys and the shell', () => {
	it('a long list takes them (the shell then leaves them), a short one leaves them to the shell', () => {
		render(long());
		row(id(0))!.focus();
		expect(key('ArrowDown').defaultPrevented).toBe(true);
		for (const instance of instances) void unmount(instance);
		instances = [];
		document.body.innerHTML = '';
		render(long().slice(0, 20));
		row(id(0))!.focus();
		expect(key('ArrowDown').defaultPrevented).toBe(false);
	});
});
