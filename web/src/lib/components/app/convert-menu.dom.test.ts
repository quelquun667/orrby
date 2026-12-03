import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AddedAddon } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import * as m from '#lib/paraglide/messages.js';
import FileList from './FileList.svelte';
import SelectionBar from './SelectionBar.svelte';

/*
 * "Convert..." in the menu of a row and in the selection bar: only when the
 * Convert component runs (the Tools service with it), and only for files of
 * one family. The dialog is its own chunk: it is mocked here, the test
 * looks at what the menu asks it to open.
 */
const open = vi.hoisted(() => vi.fn(async () => {}));
vi.mock('#lib/addons/convert/open.ts', () => ({ openConvertDialog: open }));

function entry(id: string, name: string, mime: string, kind: FileEntry['kind']): FileEntry {
	return {
		id,
		spaceId: 1,
		parentId: null,
		mime,
		thumbnail: 'none',
		kind,
		name,
		bytes: 1,
		format: '',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	};
}

const photo = entry('p1', 'photo.jpg', 'image/jpeg', 'image');
const picture = entry('p2', 'logo.png', 'image/png', 'image');
const film = entry('v1', 'clip.mp4', 'video/mp4', 'video');
const text = entry('t1', 'plan.txt', 'text/plain', 'doc');
const folder = entry('d1', 'Trips', '', 'folder');

const running: AddedAddon[] = [{ id: 'convert', state: 'added', menu: [] }];

let mounted: object[] = [];

beforeEach(() => {
	open.mockClear();
	explorer.status = 'ready';
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	session.addons = [];
	files.clearChecked();
	files.setEntries([]);
});

// The menu of the first row on screen (by name), after `pick` set the selection.
function menuOf(row: FileEntry | FileEntry[], pick?: () => void): HTMLElement[] {
	files.setEntries(Array.isArray(row) ? row : [row]);
	pick?.();
	const target = document.createElement('div');
	document.body.append(target);
	mounted.push(mount(FileList, { target }));
	flushSync();
	document.querySelector('[data-entry-id]')!.dispatchEvent(
		new MouseEvent('contextmenu', {
			bubbles: true,
			cancelable: true,
			clientX: 5,
			clientY: 5
		})
	);
	flushSync();
	return [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')];
}

const convert = (items: HTMLElement[]) =>
	items.find((item) => item.textContent?.includes(m.convert_action()));

describe('"Convert..." in the menu of a row', () => {
	it('is there for a picture when the component runs, and opens the dialog on that file', async () => {
		session.addons = running;
		const items = menuOf(photo);
		expect(items.length).toBeGreaterThan(0);
		convert(items)!.click();
		await vi.waitFor(() => expect(open).toHaveBeenCalledTimes(1));
		expect(open).toHaveBeenCalledWith([{ id: 'p1', name: 'photo.jpg' }]);
	});

	it('is there for a video', () => {
		session.addons = running;
		expect(convert(menuOf(film))).toBeDefined();
	});

	it('is not there without the component', () => {
		session.addons = [];
		const items = menuOf(photo);
		expect(items.length).toBeGreaterThan(0);
		expect(convert(items)).toBeUndefined();
	});

	it('is not there while the component waits for the Tools service', () => {
		session.addons = [{ id: 'convert', state: 'waiting_tools', menu: [] }];
		const items = menuOf(photo);
		expect(items.length).toBeGreaterThan(0);
		expect(convert(items)).toBeUndefined();
	});

	it('converts the whole selection when the row is part of it, as Download does', async () => {
		session.addons = running;
		// The first row on screen is logo.png, one of the two picked.
		const items = menuOf([photo, picture], () => files.selectAll());
		convert(items)!.click();
		await vi.waitFor(() => expect(open).toHaveBeenCalledTimes(1));
		expect(open).toHaveBeenCalledWith([
			{ id: 'p2', name: 'logo.png' },
			{ id: 'p1', name: 'photo.jpg' }
		]);
	});

	it('converts only its own row when it is outside the selection', async () => {
		session.addons = running;
		// The first row on screen is clip.mp4: not picked, and the two pictures are.
		const items = menuOf([photo, picture, film], () => {
			files.checkedIds.add('p1');
			files.checkedIds.add('p2');
		});
		convert(items)!.click();
		await vi.waitFor(() => expect(open).toHaveBeenCalledTimes(1));
		expect(open).toHaveBeenCalledWith([{ id: 'v1', name: 'clip.mp4' }]);
	});

	it('is not there for a text file or a folder', () => {
		session.addons = running;
		expect(convert(menuOf(text))).toBeUndefined();
		document.body.innerHTML = '';
		expect(convert(menuOf(folder))).toBeUndefined();
	});
});

describe('"Convert..." in the selection bar', () => {
	function bar(rows: FileEntry[]) {
		files.setEntries(rows);
		files.selectAll();
		mounted.push(mount(SelectionBar, { target: document.body }));
		flushSync();
		return [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) =>
			b.textContent?.includes(m.convert_action())
		);
	}

	it('is there for pictures, and opens the dialog on all of them', async () => {
		session.addons = running;
		const button = bar([photo, picture]);
		expect(button).toBeDefined();
		button!.click();
		await vi.waitFor(() => expect(open).toHaveBeenCalledTimes(1));
		// In the order of the list on screen: by name.
		expect(open).toHaveBeenCalledWith([
			{ id: 'p2', name: 'logo.png' },
			{ id: 'p1', name: 'photo.jpg' }
		]);
	});

	it('is not there for a mixed selection', () => {
		session.addons = running;
		expect(bar([photo, film])).toBeUndefined();
		expect(document.querySelector('[role="region"]')).not.toBeNull();
	});

	it('is not there with a text file in the selection', () => {
		session.addons = running;
		expect(bar([photo, text])).toBeUndefined();
	});

	it('is not there without the component, or with the Tools service missing', () => {
		session.addons = [];
		expect(bar([photo, picture])).toBeUndefined();
		session.addons = [{ id: 'convert', state: 'waiting_tools', menu: [] }];
		flushSync();
		expect(document.querySelector('[role="region"]')).not.toBeNull();
		expect(
			[...document.querySelectorAll('button')].find((b) =>
				b.textContent?.includes(m.convert_action())
			)
		).toBeUndefined();
	});
});
