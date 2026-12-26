import { flushSync, mount, tick, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { drag } from '#lib/files/drag.svelte.ts';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import { VIRTUAL_MIN } from '#lib/files/virtual.ts';
import * as m from '#lib/paraglide/messages.js';
import { shell } from '#lib/shell/shell.svelte.ts';
import type { Space } from '#lib/api/types.ts';
import FileList from './FileList.svelte';

/*
 * A long folder (#174) draws only the rows near the screen. These tests
 * check that what worked on a fully drawn list still works when most rows
 * are not in the page: selection, keyboard, focus, drag and drop, the row
 * that slides out, the filter, "Load more", the one context menu.
 */

// On a folder page, where the arrow keys move between rows.
vi.mock('$app/state', () => ({
	page: { route: { id: '/(app)/files/[id]' }, url: new URL('http://localhost/') }
}));

const moveTo = vi.hoisted(() => vi.fn(async () => null));
vi.mock('#lib/files/actions-gate.ts', async (original) => ({
	...(await original<typeof import('#lib/files/actions-gate.ts')>()),
	moveTo
}));

const personal = { id: 1, kind: 'personal', name: 'Alex' } as unknown as Space;
const id = (n: number) => `item-${String(n).padStart(4, '0')}`;

function entry(n: number, kind: FileEntry['kind'] = 'doc'): FileEntry {
	return {
		id: id(n),
		spaceId: 1,
		parentId: null,
		mime: kind === 'folder' ? '' : 'text/plain',
		thumbnail: 'none',
		kind,
		name: kind === 'folder' ? `${id(n)}` : `${id(n)}.txt`,
		bytes: 1,
		format: 'TXT',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	};
}

/** `count` entries in name order; the ones in `folders` are folders (listed first by the sort). */
function entries(count: number, folders: number[] = []): FileEntry[] {
	return Array.from({ length: count }, (_, n) =>
		entry(n, folders.includes(n) ? 'folder' : 'doc')
	);
}

let mounted: object[] = [];
let ul: HTMLElement;

function render(list: FileEntry[]) {
	files.setEntries(list);
	const instance = mount(FileList, { target: document.body });
	mounted.push(instance);
	flushSync();
	ul = document.querySelector('ul') as HTMLElement;
}

const row = (n: number) =>
	document.querySelector<HTMLElement>(`[data-file-row][data-entry-id="${id(n)}"]`);
const rows = () => [...document.querySelectorAll<HTMLElement>('[data-file-row]')];

/** Makes as if the list was scrolled down to `top` pixels, then lets it redraw. */
function scrollTo(top: number) {
	ul.getBoundingClientRect = () => DOMRect.fromRect({ x: 0, y: -top, width: 800, height: 0 });
	window.dispatchEvent(new Event('scroll'));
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
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	files.setEntries([]);
	files.leavingIds.clear();
	drag.entry = null;
	drag.over = null;
	moveTo.mockClear();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe('the first frame of a place (#174)', () => {
	// The frame (run at once here), a task after it, then the idle moment (a task without requestIdleCallback).
	const afterPaint = async () => {
		await new Promise((resolve) => setTimeout(resolve, 0));
		await new Promise((resolve) => setTimeout(resolve, 0));
		flushSync();
	};

	it('draws a folder of 100 rows a screen at a time, not whole', () => {
		render(entries(100));
		expect(rows().length).toBeGreaterThan(5);
		expect(rows().length).toBeLessThan(50);
	});

	it('draws the rows on screen first, then a screen on each side once painted', async () => {
		render(entries(1000));
		const first = rows().length;
		// The screen: 768 px of 50 px rows.
		expect(first).toBeLessThanOrEqual(Math.ceil(768 / 50));
		await afterPaint();
		expect(rows().length).toBeGreaterThan(first + 10);
	});

	it('draws the margin at once when the list is scrolled', () => {
		render(entries(1000));
		const first = rows().length;
		scrollTo(400 * 50);
		// The screen and the screen below it: drawn without waiting.
		expect(rows().length).toBeGreaterThan(first + 10);
		expect(row(400 + first + 3)).not.toBeNull();
	});

	it('shows a new place from its top when the list stays, without drawing the margin first (#199)', () => {
		vi.spyOn(explorer.api, 'listFolder').mockReturnValue(new Promise(() => {}));
		render(entries(1000));
		const scroller = ul.parentElement as HTMLElement;
		let scrollTop = 0;
		const writes: number[] = [];
		Object.defineProperty(scroller, 'scrollTop', {
			configurable: true,
			get: () => scrollTop,
			set: (value: number) => {
				writes.push(value);
				scrollTop = value;
			}
		});
		// Scrolled down 400 rows: the list hears it on its own element (and the window, by capture).
		scrollTop = 400 * 50;
		ul.getBoundingClientRect = () =>
			DOMRect.fromRect({ x: 0, y: -scrollTop, width: 800, height: 0 });
		scroller.dispatchEvent(new Event('scroll'));
		flushSync();
		expect(row(400)).not.toBeNull();
		void explorer.open({ folderId: 'another-top' });
		files.setEntries(entries(1000));
		explorer.status = 'ready';
		flushSync();
		// The rows of the top, drawn in the same pass, and the scroll put back.
		expect(row(1)).not.toBeNull();
		expect(row(400)).toBeNull();
		expect(writes).toEqual([0]);
		const first = rows().length;
		expect(first).toBeLessThanOrEqual(Math.ceil(768 / 50) + 1);
		// The scroll event of that reset is not someone scrolling: the margin waits for the paint.
		ul.getBoundingClientRect = () => DOMRect.fromRect({ x: 0, y: 0, width: 800, height: 0 });
		scroller.dispatchEvent(new Event('scroll'));
		flushSync();
		expect(rows().length).toBe(first);
	});

	it('leaves the scroll alone for a new place when the list was not scrolled (#199)', () => {
		vi.spyOn(explorer.api, 'listFolder').mockReturnValue(new Promise(() => {}));
		render(entries(1000));
		const scroller = ul.parentElement as HTMLElement;
		const writes: number[] = [];
		Object.defineProperty(scroller, 'scrollTop', {
			configurable: true,
			get: () => 0,
			set: (value: number) => void writes.push(value)
		});
		void explorer.open({ folderId: 'another-unscrolled' });
		files.setEntries(entries(1000));
		explorer.status = 'ready';
		flushSync();
		expect(row(0)).not.toBeNull();
		expect(writes).toEqual([]);
	});

	it('starts again from the screen when another place is shown in the same list', async () => {
		vi.spyOn(explorer.api, 'listFolder').mockReturnValue(new Promise(() => {}));
		render(entries(1000));
		await afterPaint();
		const wide = rows().length;
		void explorer.open({ folderId: 'another' });
		files.setEntries(entries(1000));
		explorer.status = 'ready';
		flushSync();
		expect(rows().length).toBeLessThan(wide);
		await afterPaint();
		expect(rows().length).toBe(wide);
	});
});

describe('a long list', () => {
	it('draws only the rows near the screen, each telling its place in the whole list', () => {
		render(entries(1000));
		const drawn = rows();
		expect(drawn.length).toBeGreaterThan(10);
		expect(drawn.length).toBeLessThan(100);
		const first = row(0)!.closest('li')!;
		expect(first.getAttribute('aria-setsize')).toBe('1000');
		expect(first.getAttribute('aria-posinset')).toBe('1');
		// The box is as tall as the whole list: the scroll bar is the real one.
		expect(ul.style.height).toBe(`${1000 * 50}px`);
	});

	it('a short list is drawn whole, as before, without the set size', () => {
		render(entries(VIRTUAL_MIN - 1));
		expect(rows()).toHaveLength(VIRTUAL_MIN - 1);
		expect(row(0)!.closest('li')!.hasAttribute('aria-setsize')).toBe(false);
	});

	it('scrolling draws the rows that come on screen, at their own offset', () => {
		render(entries(1000));
		expect(row(500)).toBeNull();
		scrollTo(500 * 50);
		expect(row(500)).not.toBeNull();
		expect(row(500)!.closest('li')!.style.top).toBe(`${500 * 50}px`);
		expect(row(0)).toBeNull();
	});
});

describe('selection', () => {
	it('Shift picks a range through rows that are not drawn', () => {
		render(entries(1000));
		// The selected row stays drawn, wherever it is.
		files.select(id(600));
		flushSync();
		expect(row(600)).not.toBeNull();
		row(5)!.dispatchEvent(new MouseEvent('click', { bubbles: true, shiftKey: true }));
		flushSync();
		expect(files.checkedIds.size).toBe(596);
		expect(files.checkedIds.has(id(300))).toBe(true);
		expect(row(5)!.getAttribute('aria-pressed')).toBe('true');
		expect(row(600)!.getAttribute('aria-pressed')).toBe('true');
	});

	it('a click picks the row; Select all reaches the rows that are not drawn', () => {
		render(entries(1000));
		row(3)!.click();
		flushSync();
		expect(files.selectedId).toBe(id(3));
		expect(row(3)!.getAttribute('aria-pressed')).toBe('true');
		files.selectAll();
		flushSync();
		expect(files.checkedIds.size).toBe(1000);
		scrollTo(900 * 50);
		expect(row(900)!.getAttribute('aria-pressed')).toBe('true');
	});

	it('a row picked from elsewhere is drawn and brought on screen', () => {
		const scroll = vi.spyOn(Element.prototype, 'scrollIntoView');
		render(entries(1000));
		files.select(id(800));
		flushSync();
		expect(row(800)).not.toBeNull();
		return tick().then(() => {
			expect(scroll.mock.contexts).toContain(row(800));
		});
	});
});

describe('keyboard and focus', () => {
	it('the arrows go past the drawn rows, bringing each row on screen', async () => {
		render(entries(1000));
		row(0)!.focus();
		for (let i = 0; i < 60; i++) {
			expect(key('ArrowDown').defaultPrevented).toBe(true);
			await tick();
		}
		expect(document.activeElement).toBe(row(60));
		expect(files.selectedId).toBe(id(60));
		key('ArrowUp');
		await tick();
		expect(document.activeElement).toBe(row(59));
	});

	it('the focused row keeps the focus when it leaves the screen and comes back', () => {
		render(entries(1000));
		// Two rows far away are picked: the focus does not change the selection then.
		files.select(id(900));
		files.toggleChecked(id(901));
		flushSync();
		row(2)!.focus();
		expect(files.selectedId).toBe(id(901));
		scrollTo(700 * 50);
		expect(row(700)).not.toBeNull();
		expect(document.activeElement).toBe(row(2));
		scrollTo(0);
		expect(document.activeElement).toBe(row(2));
	});

	it('in tiles, up and down move by a whole line of the grid', async () => {
		// jsdom gives a list 40 px of padding (Tailwind takes it off in a browser): 700 px for the tiles.
		vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(740);
		shell.setView('grid');
		render(entries(1000));
		// 700 px: four tiles of 166 px a line.
		const left = (n: number) => parseFloat(row(n)!.closest('li')!.style.left);
		expect(left(5) - left(4)).toBe(166 + 12);
		expect(left(4)).toBe(left(0));
		expect(row(4)!.closest('li')!.style.width).toBe('166px');
		row(1)!.focus();
		key('ArrowDown');
		await tick();
		expect(document.activeElement).toBe(row(5));
		key('ArrowRight');
		await tick();
		expect(document.activeElement).toBe(row(6));
	});

	it('leaves the arrows alone while typing in a field', () => {
		render(entries(1000));
		const field = document.createElement('input');
		document.body.append(field);
		field.focus();
		expect(key('ArrowDown').defaultPrevented).toBe(false);
	});
});

describe('drag and drop', () => {
	it('a row dropped on a folder moves there, even after scrolling away from the row', () => {
		render(entries(1000, [1]));
		files.select(id(700));
		flushSync();
		const dragged = row(700)!.closest('li')!;
		const start = new Event('dragstart', { bubbles: true }) as DragEvent;
		Object.defineProperty(start, 'dataTransfer', {
			value: { setData() {}, effectAllowed: '', types: [] }
		});
		dragged.dispatchEvent(start);
		files.select(null);
		flushSync();
		// The dragged row stays in the page, so that its dragend still comes.
		expect(row(700)).not.toBeNull();
		const folder = row(1)!.closest('li')!;
		const over = new Event('dragover', { bubbles: true, cancelable: true });
		folder.dispatchEvent(over);
		flushSync();
		expect(over.defaultPrevented).toBe(true);
		expect(row(1)!.dataset.drop).toBe('true');
		folder.dispatchEvent(new Event('drop', { bubbles: true, cancelable: true }));
		expect(moveTo).toHaveBeenCalledWith(
			expect.objectContaining({ id: id(700) }),
			expect.objectContaining({ id: id(1) })
		);
	});

	it('files dragged from outside light up a folder row', () => {
		render(entries(1000, [1]));
		const over = new Event('dragover', { bubbles: true, cancelable: true });
		Object.defineProperty(over, 'dataTransfer', {
			value: { types: ['Files'], dropEffect: '' }
		});
		row(1)!.closest('li')!.dispatchEvent(over);
		flushSync();
		expect(over.defaultPrevented).toBe(true);
		expect(drag.over).toEqual({ key: `row:${id(1)}`, kind: 'upload' });
	});

	it('a passage (#321) takes neither a row nor files', () => {
		const list = entries(10, [1, 2]);
		list[1] = { ...list[1], passage: true };
		render(list);
		const passage = row(1)!.closest('li')!;
		// Files from outside.
		const outside = new Event('dragover', { bubbles: true, cancelable: true });
		Object.defineProperty(outside, 'dataTransfer', {
			value: { types: ['Files'], dropEffect: '' }
		});
		passage.dispatchEvent(outside);
		flushSync();
		expect(outside.defaultPrevented).toBe(false);
		expect(drag.over).toBeNull();
		// A row of the list.
		const start = new Event('dragstart', { bubbles: true }) as DragEvent;
		Object.defineProperty(start, 'dataTransfer', {
			value: { setData() {}, effectAllowed: '', types: [] }
		});
		row(5)!.closest('li')!.dispatchEvent(start);
		const over = new Event('dragover', { bubbles: true, cancelable: true });
		passage.dispatchEvent(over);
		flushSync();
		expect(over.defaultPrevented).toBe(false);
		passage.dispatchEvent(new Event('drop', { bubbles: true, cancelable: true }));
		expect(moveTo).not.toHaveBeenCalled();
		// The folder next to it still takes the row.
		const near = new Event('dragover', { bubbles: true, cancelable: true });
		row(2)!.closest('li')!.dispatchEvent(near);
		flushSync();
		expect(near.defaultPrevented).toBe(true);
		expect(row(2)!.dataset.drop).toBe('true');
	});
});

describe('what goes around the rows', () => {
	it('a row that leaves slides out', () => {
		render(entries(1000));
		files.leavingIds.add(id(4));
		flushSync();
		expect(row(4)!.closest('li')!.className).toContain('opacity-0');
	});

	it('the filter draws the rows it keeps', () => {
		render(entries(1000));
		files.query = 'item-0999';
		flushSync();
		expect(rows().map((r) => r.dataset.entryId)).toEqual([id(999)]);
		files.query = '';
		flushSync();
		expect(row(0)!.closest('li')!.getAttribute('aria-setsize')).toBe('1000');
	});

	it('"Load more" stays under the list', () => {
		explorer.nextCursor = 'next';
		render(entries(1000));
		const more = [...document.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === m.recent_more()
		);
		expect(more).toBeDefined();
	});
});

describe('the context menu', () => {
	const menuItems = () => [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')];
	const rightClick = (target: Element) =>
		target.dispatchEvent(
			new MouseEvent('contextmenu', {
				bubbles: true,
				cancelable: true,
				clientX: 5,
				clientY: 5
			})
		);

	it('is one for the whole list, drawn only once asked for', () => {
		render(entries(1000));
		expect(document.querySelectorAll('[data-context-menu-trigger]')).toHaveLength(1);
		expect(document.querySelector('[role="menu"]')).toBeNull();
		rightClick(row(7)!);
		flushSync();
		expect(menuItems().map((i) => i.textContent?.trim())).toEqual(
			expect.arrayContaining([m.action_open(), m.action_rename(), m.action_trash()])
		);
	});

	it('acts on the row it was opened on', () => {
		render(entries(1000));
		rightClick(row(7)!);
		flushSync();
		menuItems()
			.find((i) => i.textContent?.includes(m.action_details()))!
			.click();
		flushSync();
		expect(files.selectedId).toBe(id(7));
	});

	it('opens the menu of the empty part, not a row menu, between the rows (#98)', () => {
		render(entries(1000));
		const event = new MouseEvent('contextmenu', { bubbles: true, cancelable: true });
		ul.dispatchEvent(event);
		flushSync();
		expect(document.querySelectorAll('[role="menu"]')).toHaveLength(1);
		const texts = menuItems().map((item) => item.textContent ?? '');
		expect(texts.some((text) => text.includes(m.clip_menu_refresh()))).toBe(true);
		expect(texts.some((text) => text.includes(m.action_rename()))).toBe(false);
		expect(event.defaultPrevented).toBe(true);
	});

	it('opened from the keyboard, it gives the focus back to its row on Escape', async () => {
		render(entries(1000));
		row(4)!.focus();
		// Shift+F10 and the Menu key: the browser sends contextmenu to the focused row.
		rightClick(row(4)!);
		flushSync();
		await tick();
		expect(menuItems().length).toBeGreaterThan(3);
		const menu = document.querySelector<HTMLElement>('[role="menu"]')!;
		menu.dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
		);
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 50));
		flushSync();
		expect(document.querySelector('[role="menu"]')).toBeNull();
		expect(document.activeElement).toBe(row(4));
	});
});

describe('the Tab order', () => {
	const stops = () => rows().filter((r) => r.tabIndex === 0);

	it('holds one row of a long list, the first drawn, so that Tab leaves the list', () => {
		render(entries(1000));
		expect(stops()).toEqual([row(0)]);
		scrollTo(500 * 50);
		// Nothing focused or selected: the first row drawn takes it, never none.
		expect(stops()).toHaveLength(1);
		expect(stops()[0]).toBe(rows()[0]);
	});

	it('keeps the focused row as the stop when the list is scrolled away from it', () => {
		render(entries(1000));
		row(5)!.focus();
		scrollTo(700 * 50);
		expect(row(5)).not.toBeNull();
		expect(stops()).toEqual([row(5)]);
	});

	it('keeps the focused row as the stop when the selection moves elsewhere', () => {
		render(entries(VIRTUAL_MIN - 1));
		row(5)!.focus();
		files.select(id(9));
		flushSync();
		expect(stops()).toEqual([row(5)]);
	});

	it('holds one row of a short list too, the selected one', () => {
		render(entries(VIRTUAL_MIN - 1));
		expect(stops()).toEqual([row(0)]);
		files.select(id(7));
		flushSync();
		expect(stops()).toEqual([row(7)]);
	});
});

describe('crossing the long list threshold', () => {
	it('keeps the focus on its row when the list shrinks below it and grows back', () => {
		render(entries(VIRTUAL_MIN + 50));
		const focused = row(5)!;
		focused.focus();
		files.setEntries(entries(VIRTUAL_MIN - 10));
		flushSync();
		expect(rows()).toHaveLength(VIRTUAL_MIN - 10);
		expect(document.activeElement).toBe(focused);
		files.setEntries(entries(VIRTUAL_MIN + 50));
		flushSync();
		expect(document.activeElement).toBe(focused);
		expect(row(5)).toBe(focused);
	});

	it('keeps the focus and the selection when the filter takes the list across it', () => {
		render(entries(VIRTUAL_MIN + 50));
		const focused = row(5)!;
		focused.focus();
		expect(files.selectedId).toBe(id(5));
		// item-0000 to item-0009: below the threshold.
		files.query = 'item-000';
		flushSync();
		expect(rows()).toHaveLength(10);
		expect(document.activeElement).toBe(focused);
		expect(files.selectedId).toBe(id(5));
		files.query = '';
		flushSync();
		expect(document.activeElement).toBe(focused);
	});
});

describe('the provisional row of a new folder', () => {
	const provisional = () =>
		document.querySelector<HTMLElement>('[data-file-row][data-entry-id^="provisional-"]');

	for (const [mode, count] of [
		['a short list', 20],
		['a long list', 250]
	] as const) {
		it(`keeps its element and its focus when the real row arrives, in ${mode}`, async () => {
			render(entries(count));
			let answer!: (response: { node: unknown }) => void;
			vi.spyOn(explorer.api, 'createFolder').mockImplementation(
				() => new Promise((resolve) => (answer = resolve as never))
			);
			const done = explorer.createFolder('A new one');
			flushSync();
			const before = provisional()!;
			expect(before).not.toBeNull();
			before.focus();
			expect(document.activeElement).toBe(before);
			answer({
				node: {
					id: 'real-folder',
					spaceId: 1,
					parentId: null,
					name: 'A new one',
					isDir: true,
					size: 0,
					mime: '',
					thumbnail: 'none',
					createdAt: '2026-11-01T00:00:00Z',
					modifiedAt: '2026-11-01T00:00:00Z'
				}
			});
			await done;
			flushSync();
			const after = document.querySelector<HTMLElement>('[data-entry-id="real-folder"]');
			expect(provisional()).toBeNull();
			expect(after).toBe(before);
			expect(document.activeElement).toBe(before);
		});
	}
});
