import { describe, expect, it } from 'vitest';
import { emptyMenuItems, keepsBrowserMenu, pasteBarShown, shortcutHint } from './empty-menu.ts';

const keys = (items: { key: string }[]) => items.map((item) => item.key);

describe('emptyMenuItems', () => {
	it('lists the six entries in a folder that can be written, Paste disabled with an empty clipboard', () => {
		const items = emptyMenuItems('folder', true, 0);
		expect(keys(items)).toEqual([
			'new-folder',
			'send-files',
			'send-folder',
			'paste',
			'separator',
			'select-all',
			'refresh'
		]);
		expect(items.find((item) => item.key === 'paste')?.disabled).toBe(true);
	});

	it('enables Paste as soon as Orrby holds something', () => {
		const items = emptyMenuItems('folder', true, 3);
		expect(items.find((item) => item.key === 'paste')?.disabled).toBe(false);
	});

	it('leaves the four writing entries out without the right to write', () => {
		expect(keys(emptyMenuItems('folder', false, 2))).toEqual(['select-all', 'refresh']);
	});

	it('keeps Upload for a drop box, which sends but cannot change or paste', () => {
		expect(keys(emptyMenuItems('folder', false, 2, true))).toEqual([
			'send-files',
			'send-folder',
			'separator',
			'select-all',
			'refresh'
		]);
	});

	it('offers only Select all and Refresh in a collection, whatever the rights', () => {
		expect(keys(emptyMenuItems('collection', true, 2, true))).toEqual([
			'select-all',
			'refresh'
		]);
	});
});

describe('shortcutHint', () => {
	it('writes Ctrl+ or the command sign by platform', () => {
		expect(shortcutHint('C', 'Linux x86_64')).toBe('Ctrl+C');
		expect(shortcutHint('X', 'Win32')).toBe('Ctrl+X');
		expect(shortcutHint('C', 'MacIntel')).toBe('⌘C');
	});
});

describe('pasteBarShown', () => {
	const base = { clipCount: 2, inCollection: false, canWrite: true };

	it('shows the bar when Orrby holds something and a folder that can be written is open', () => {
		expect(pasteBarShown(base)).toBe(true);
	});

	it('hides it with nothing to paste, in a collection, or without the right to write', () => {
		expect(pasteBarShown({ ...base, clipCount: 0 })).toBe(false);
		expect(pasteBarShown({ ...base, inCollection: true })).toBe(false);
		expect(pasteBarShown({ ...base, canWrite: false })).toBe(false);
	});
});

describe('keepsBrowserMenu', () => {
	it('keeps the browser menu in text fields, never elsewhere', () => {
		expect(keepsBrowserMenu({ tagName: 'INPUT' } as unknown as EventTarget)).toBe(true);
		expect(keepsBrowserMenu({ tagName: 'TEXTAREA' } as unknown as EventTarget)).toBe(true);
		expect(keepsBrowserMenu({ isContentEditable: true } as unknown as EventTarget)).toBe(true);
		expect(keepsBrowserMenu({ tagName: 'DIV' } as unknown as EventTarget)).toBe(false);
		expect(keepsBrowserMenu(null)).toBe(false);
	});
});
