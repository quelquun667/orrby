import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync } from 'svelte';
import { clipboard } from '#lib/files/clipboard.svelte.ts';
import { files } from '#lib/files/explorer.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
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
 * Copy, Cut and "Paste into this folder" in the menu of a row (#98), and the
 * Menu key, which opens that menu from the keyboard.
 */
const pasteHere = vi.hoisted(() => vi.fn(async () => {}));
vi.mock('#lib/files/copy.ts', () => ({ pasteHere }));

const plan = entry('a', 'plan.txt');
const trips = entry('d', 'Trips', 'folder');

beforeEach(() => pasteHere.mockClear());
afterEach(cleanUp);

const first = () => document.querySelector('[data-entry-id]')!;
const item = (label: string) => menuItems().find((it) => it.textContent?.includes(label))!;

describe('Copy and Cut in the menu of a row', () => {
	it('copies the row, with the shortcut beside it', () => {
		openFolder([plan]);
		render(FileList);
		contextMenuOn(first());
		expect(item(m.clip_menu_copy()).textContent).toMatch(/Ctrl\+C|⌘C/);
		item(m.clip_menu_copy()).click();
		flushSync();
		expect(clipboard.mode).toBe('copy');
		expect(clipboard.items.map((it) => it.id)).toEqual(['a']);
	});

	it('cuts the row, which is then drawn at half strength and said to be cut', () => {
		openFolder([plan]);
		render(FileList);
		contextMenuOn(first());
		item(m.clip_menu_cut()).click();
		flushSync();
		expect(clipboard.mode).toBe('cut');
		const row = document.querySelector('[data-entry-id="a"]')!;
		expect(row.getAttribute('aria-description')).toBe(m.clip_menu_cut_flag());
		expect(row.closest('li')!.className).toContain('opacity-50');
	});

	it('takes the whole selection when the row is part of it', () => {
		openFolder([plan, entry('b', 'notes.txt')]);
		render(FileList);
		files.selectAll();
		flushSync();
		contextMenuOn(first());
		item(m.clip_menu_copy()).click();
		flushSync();
		expect(clipboard.items).toHaveLength(2);
	});

	it('has no Cut without the right to move, but keeps Copy', () => {
		openFolder([plan], 'read');
		render(FileList);
		contextMenuOn(first());
		const texts = menuTexts();
		expect(texts.some((text) => text.includes(m.clip_menu_copy()))).toBe(true);
		expect(texts.some((text) => text.includes(m.clip_menu_cut()))).toBe(false);
	});

	it('does not mark a copied row', () => {
		openFolder([plan]);
		clipboard.copy([plan]);
		render(FileList);
		const row = document.querySelector('[data-entry-id="a"]')!;
		expect(row.hasAttribute('aria-description')).toBe(false);
	});
});

describe('Paste into this folder', () => {
	it('is in the menu of a folder that can be written, when Orrby holds something', () => {
		openFolder([trips]);
		clipboard.copy([plan]);
		render(FileList);
		contextMenuOn(first());
		item(m.clip_menu_paste_here()).click();
		flushSync();
		expect(pasteHere).toHaveBeenCalledWith({ spaceId: 1, parentId: 'd', name: 'Trips' });
	});

	it('is not there with an empty clipboard, on a file, or without the right to write', () => {
		openFolder([trips, plan]);
		render(FileList);
		contextMenuOn(first());
		expect(menuTexts()).not.toContain(m.clip_menu_paste_here());
		cleanUp();

		openFolder([trips, plan]);
		clipboard.copy([plan]);
		render(FileList);
		contextMenuOn(document.querySelector('[data-entry-id="a"]')!);
		expect(menuTexts()).not.toContain(m.clip_menu_paste_here());
		cleanUp();

		openFolder([trips], 'read');
		clipboard.copy([plan]);
		render(FileList);
		contextMenuOn(first());
		expect(menuTexts()).not.toContain(m.clip_menu_paste_here());
	});
});

describe('the Menu key', () => {
	const press = (target: Element, init: KeyboardEventInit) => {
		target.dispatchEvent(
			new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init })
		);
		flushSync();
	};

	it('opens the menu of the row that has the focus', () => {
		openFolder([plan]);
		render(FileList);
		const row = document.querySelector<HTMLElement>('[data-entry-id="a"]')!;
		row.focus();
		press(row, { key: 'ContextMenu' });
		expect(menuTexts()).toContain(m.action_rename());
	});

	it('opens the menu of the empty part, with Shift+F10, when no row has the focus', () => {
		openFolder([plan]);
		render(FileList);
		press(document.body, { key: 'F10', shiftKey: true });
		expect(menuTexts()).toContain(m.clip_menu_refresh());
	});

	it('one press opens one menu, and the focus goes to its first item', async () => {
		openFolder([plan]);
		render(FileList);
		const row = document.querySelector<HTMLElement>('[data-entry-id="a"]')!;
		row.focus();
		press(row, { key: 'ContextMenu' });
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(document.querySelectorAll('[role="menu"]')).toHaveLength(1);
		expect(document.activeElement).toBe(menuItems()[0]);
	});

	it('does nothing in a text field inside a row (the rename field)', () => {
		openFolder([plan]);
		render(FileList);
		const row = document.querySelector<HTMLElement>('[data-file-row]')!;
		const field = document.createElement('input');
		row.append(field);
		press(field, { key: 'ContextMenu' });
		expect(menuItems()).toHaveLength(0);
	});

	it('does nothing in a text field', () => {
		openFolder([plan]);
		render(FileList);
		const field = document.createElement('input');
		document.body.append(field);
		press(field, { key: 'ContextMenu' });
		expect(menuItems()).toHaveLength(0);
	});
});
