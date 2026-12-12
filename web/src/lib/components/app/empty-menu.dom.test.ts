import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync } from 'svelte';
import { clipboard } from '#lib/files/clipboard.svelte.ts';
import { files } from '#lib/files/explorer.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { shell } from '#lib/shell/shell.svelte.ts';
import FileList from './FileList.svelte';
import {
	cleanUp,
	contextMenuOn,
	entry,
	menuItems,
	menuTexts,
	openFolder,
	render
} from './menu-test-kit.ts';

/*
 * The menu of the empty part of the list (#98): a right click anywhere in the
 * list that is not a row. A row keeps its own menu, a text field the browser's.
 */
const pasteHere = vi.hoisted(() => vi.fn(async () => {}));
vi.mock('#lib/files/copy.ts', () => ({ pasteHere }));

const rows = [entry('a', 'plan.txt'), entry('b', 'notes.txt')];

beforeEach(() => pasteHere.mockClear());
afterEach(() => {
	vi.restoreAllMocks();
	cleanUp();
});

/** The part of the list that is not a row: the list's own element. */
const emptyPart = () => document.querySelector('ul')!;

describe('the menu of the empty part of the list', () => {
	it('lists its six entries in a folder that can be written, Paste disabled with nothing to paste', () => {
		openFolder(rows);
		render(FileList);
		contextMenuOn(emptyPart());
		expect(menuTexts()).toEqual([
			m.action_new_folder(),
			m.action_send_files(),
			m.action_send_folder(),
			m.clip_menu_paste(),
			m.clip_menu_select_all(),
			m.clip_menu_refresh()
		]);
		const paste = menuItems()[3];
		expect(paste.getAttribute('aria-disabled')).toBe('true');
	});

	it('pastes into the folder on screen when Orrby holds something', () => {
		openFolder(rows);
		clipboard.copy([entry('z', 'other.txt')]);
		render(FileList);
		contextMenuOn(emptyPart());
		const paste = menuItems()[3];
		expect(paste.getAttribute('aria-disabled')).not.toBe('true');
		paste.click();
		flushSync();
		expect(pasteHere).toHaveBeenCalledTimes(1);
		expect(pasteHere).toHaveBeenCalledWith(
			expect.objectContaining({ spaceId: 1, parentId: null })
		);
	});

	it('is open on the whole zone of the list, not only on the rows element', () => {
		openFolder(rows);
		const zone = render(FileList);
		contextMenuOn(zone.querySelector('.overflow-y-auto')!);
		expect(menuTexts()).toContain(m.clip_menu_refresh());
	});

	it('is there in a folder with nothing in it, where Paste is most wanted', () => {
		openFolder([]);
		clipboard.cut([entry('z', 'other.txt')]);
		const zone = render(FileList);
		contextMenuOn(zone.querySelector('[role="status"]')!);
		expect(menuTexts()).toContain(m.clip_menu_paste());
	});

	it('leaves out the four writing entries without the right to write', () => {
		openFolder(rows, 'read');
		render(FileList);
		contextMenuOn(emptyPart());
		expect(menuTexts()).toEqual([m.clip_menu_select_all(), m.clip_menu_refresh()]);
	});

	it('offers only Select all and Refresh in a collection', () => {
		openFolder(rows, 'write', 'recent');
		render(FileList);
		contextMenuOn(emptyPart());
		expect(menuTexts()).toEqual([m.clip_menu_select_all(), m.clip_menu_refresh()]);
	});

	it('selects every row with Select all', () => {
		openFolder(rows);
		render(FileList);
		contextMenuOn(emptyPart());
		menuItems()
			.find((item) => item.textContent?.includes(m.clip_menu_select_all()))!
			.click();
		flushSync();
		expect(files.targets).toHaveLength(2);
	});

	it('is not the menu of a row: a right click on a row keeps its own', () => {
		openFolder(rows);
		render(FileList);
		contextMenuOn(document.querySelector('[data-entry-id]')!);
		const texts = menuTexts();
		expect(texts).toContain(m.action_rename());
		expect(texts).not.toContain(m.clip_menu_refresh());
		expect(texts).not.toContain(m.clip_menu_select_all());
	});

	it('has no empty menu on a phone, where a long press on the empty part does nothing', () => {
		vi.spyOn(shell, 'isPhone', 'get').mockReturnValue(true);
		openFolder(rows);
		render(FileList);
		contextMenuOn(emptyPart());
		expect(menuItems()).toHaveLength(0);
	});

	it('never opens in a text field, where the browser keeps its menu', () => {
		openFolder(rows);
		const zone = render(FileList);
		const field = document.createElement('input');
		zone.querySelector('.overflow-y-auto')!.append(field);
		field.dispatchEvent(
			new MouseEvent('contextmenu', {
				bubbles: true,
				cancelable: true,
				clientX: 5,
				clientY: 5
			})
		);
		flushSync();
		expect(menuItems()).toHaveLength(0);
	});
});
