import { describe, expect, it } from 'vitest';
import {
	arrowTarget,
	gridColumns,
	shortcutFor,
	stemLength,
	type KeyLike,
	type ShellShortcut
} from './keys.ts';

function press(key: string, init: Partial<KeyLike> = {}) {
	return shortcutFor({
		key,
		ctrlKey: false,
		metaKey: false,
		altKey: false,
		shiftKey: false,
		target: { tagName: 'BODY' },
		...init
	});
}

/** A target that sits inside a dialog, or inside a menu. */
const inside = (selector: string) => ({
	tagName: 'BUTTON',
	closest: (wanted: string) => (wanted.includes(selector) ? {} : null)
});
const onRow = {
	tagName: 'BUTTON',
	closest: (wanted: string) => (wanted === '[data-file-row]' ? {} : null)
};
const onSidebar = { tagName: 'A', closest: () => null };

describe('one shortcut per key', () => {
	const cases: [string, string, Partial<KeyLike>, ShellShortcut][] = [
		['arrow up', 'ArrowUp', {}, 'up'],
		['arrow down', 'ArrowDown', {}, 'down'],
		['arrow left', 'ArrowLeft', {}, 'left'],
		['arrow right', 'ArrowRight', {}, 'right'],
		['Backspace', 'Backspace', {}, 'parent'],
		['Delete', 'Delete', {}, 'trash'],
		['F2', 'F2', {}, 'rename'],
		['Ctrl+A', 'a', { ctrlKey: true }, 'select-all'],
		['/', '/', {}, 'filter'],
		['Cmd+A', 'A', { metaKey: true }, 'select-all'],
		['I', 'i', {}, 'details'],
		['N', 'n', {}, 'new-folder'],
		['U', 'u', {}, 'upload'],
		['?', '?', { shiftKey: true }, 'help'],
		['? without Shift (other layouts)', '?', {}, 'help'],
		['Escape', 'Escape', {}, 'clear-selection']
	];

	it.each(cases)('%s', (_name, key, init, expected) => {
		expect(press(key, init)).toBe(expected);
		// From a file row too, where the focus usually is.
		expect(press(key, { ...init, target: onRow })).toBe(expected);
	});
});

describe('never while typing', () => {
	const fields = [
		{ tagName: 'INPUT' },
		{ tagName: 'TEXTAREA' },
		{ tagName: 'SELECT' },
		{ tagName: 'DIV', isContentEditable: true }
	];
	const keys: [string, Partial<KeyLike>][] = [
		['ArrowDown', {}],
		['Backspace', {}],
		['Delete', {}],
		['F2', {}],
		['a', { ctrlKey: true }],
		['i', {}],
		['n', {}],
		['u', {}],
		['?', { shiftKey: true }],
		['Escape', {}]
	];

	it.each(keys)('%s is left to the field', (key, init) => {
		for (const target of fields) expect(press(key, { ...init, target })).toBeNull();
	});
});

describe('never under a dialog', () => {
	const keys: [string, Partial<KeyLike>][] = [
		['ArrowDown', {}],
		['Backspace', {}],
		['Delete', {}],
		['F2', {}],
		['a', { ctrlKey: true }],
		['i', {}],
		['n', {}],
		['u', {}],
		['?', { shiftKey: true }],
		['/', {}],
		['Escape', {}],
		['k', { ctrlKey: true }]
	];

	it.each(keys)('%s does nothing while a dialog is open somewhere', (key, init) => {
		expect(press(key, { ...init, modalOpen: true })).toBeNull();
	});

	it.each(keys.filter(([key]) => key !== 'k'))(
		'%s does nothing from inside a dialog or menu',
		(key, init) => {
			expect(press(key, { ...init, target: inside('[role="dialog"]') })).toBeNull();
			expect(press(key, { ...init, target: inside('[role="menu"]') })).toBeNull();
		}
	);
});

describe('the keys that act on files need the file list', () => {
	it.each(['ArrowDown', 'Backspace', 'Delete', 'F2', 'Escape'])(
		'%s on the sidebar is not for the files',
		(key) => {
			expect(press(key, { target: onSidebar })).toBeNull();
		}
	);

	it('Ctrl+A on the sidebar leaves the page alone', () => {
		expect(press('a', { ctrlKey: true, target: onSidebar })).toBeNull();
	});

	it('I, N, U and ? work from anywhere outside a field', () => {
		for (const key of ['i', 'n', 'u', '?'])
			expect(press(key, { target: onSidebar })).not.toBeNull();
	});

	it('a modifier turns a plain key into something else', () => {
		expect(press('Delete', { ctrlKey: true })).toBeNull();
		expect(press('n', { metaKey: true })).toBeNull();
		expect(press('u', { altKey: true })).toBeNull();
		expect(press('F2', { shiftKey: true })).toBeNull();
	});
});

describe('arrowTarget', () => {
	it('lands on the first row from nowhere, the last for up and left', () => {
		expect(arrowTarget('down', -1, 5, 1)).toBe(0);
		expect(arrowTarget('up', -1, 5, 1)).toBe(4);
		expect(arrowTarget('right', -1, 5, 3)).toBe(0);
		expect(arrowTarget('left', -1, 5, 3)).toBe(4);
	});

	it('steps one row in a list and stops at the ends', () => {
		expect(arrowTarget('down', 1, 5, 1)).toBe(2);
		expect(arrowTarget('up', 1, 5, 1)).toBe(0);
		expect(arrowTarget('up', 0, 5, 1)).toBeNull();
		expect(arrowTarget('down', 4, 5, 1)).toBeNull();
	});

	it('left and right do nothing in a list', () => {
		expect(arrowTarget('left', 2, 5, 1)).toBeNull();
		expect(arrowTarget('right', 2, 5, 1)).toBeNull();
	});

	it('moves by a whole line in a grid, by one tile sideways', () => {
		expect(arrowTarget('down', 1, 9, 3)).toBe(4);
		expect(arrowTarget('up', 4, 9, 3)).toBe(1);
		expect(arrowTarget('right', 1, 9, 3)).toBe(2);
		expect(arrowTarget('left', 1, 9, 3)).toBe(0);
		expect(arrowTarget('down', 7, 9, 3)).toBeNull();
	});

	it('has nowhere to go with no rows', () => {
		expect(arrowTarget('down', -1, 0, 1)).toBeNull();
	});
});

describe('gridColumns', () => {
	it('counts the tiles that share the first top', () => {
		expect(gridColumns([10, 10, 10, 190, 190])).toBe(3);
		expect(gridColumns([0])).toBe(1);
		expect(gridColumns([])).toBe(1);
	});
});

describe('stemLength', () => {
	it('stops before the extension', () => {
		expect(stemLength('report.pdf')).toBe(6);
		expect(stemLength('archive.tar.gz')).toBe(11);
	});

	it('keeps a name with no extension, or a dot file, whole', () => {
		expect(stemLength('Makefile')).toBe(8);
		expect(stemLength('.gitignore')).toBe(10);
	});
});
