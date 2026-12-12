import { describe, expect, it } from 'vitest';
import {
	clipboardEventApplies,
	inFileArea,
	isTyping,
	searchHint,
	shortcutApplies,
	shortcutFor,
	type KeyLike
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

describe('shortcutFor', () => {
	it('Ctrl+K and Cmd+K open the palette', () => {
		expect(press('k', { ctrlKey: true })).toBe('search');
		expect(press('K', { metaKey: true })).toBe('search');
	});

	it('Ctrl+K works from inside a text field too', () => {
		expect(press('k', { ctrlKey: true, target: { tagName: 'INPUT' } })).toBe('search');
	});

	it('/ puts the cursor in the folder filter, but only in the explorer and never while typing', () => {
		expect(press('/')).toBe('filter');
		expect(press('/', { target: { tagName: 'INPUT' } })).toBeNull();
		expect(press('/', { ctrlKey: true })).toBeNull();
		expect(shortcutApplies('filter', true)).toBe(true);
		expect(shortcutApplies('filter', false)).toBe(false);
		// Ctrl+K opens the palette on every page.
		expect(shortcutApplies('search', false)).toBe(true);
	});

	it('I toggles the details', () => {
		expect(press('i')).toBe('details');
		expect(press('I')).toBe('details');
	});

	it('I is just a letter in a text field', () => {
		expect(press('i', { target: { tagName: 'INPUT' } })).toBeNull();
		expect(press('i', { target: { tagName: 'TEXTAREA' } })).toBeNull();
		expect(press('i', { target: { tagName: 'DIV', isContentEditable: true } })).toBeNull();
	});

	it('ignores I with a modifier, and plain K', () => {
		expect(press('i', { ctrlKey: true })).toBeNull();
		expect(press('i', { altKey: true })).toBeNull();
		expect(press('k')).toBeNull();
	});

	it('ignores a key that was already handled', () => {
		expect(press('i', { defaultPrevented: true })).toBeNull();
	});
});

describe('isTyping', () => {
	it('is false without a target', () => {
		expect(isTyping(null)).toBe(false);
	});
});

describe('searchHint', () => {
	it('uses the Command symbol on Apple platforms', () => {
		expect(searchHint('MacIntel')).toBe('⌘K');
		expect(searchHint('iPhone')).toBe('⌘K');
		expect(searchHint('Linux x86_64')).toBe('Ctrl K');
		expect(searchHint('Win32')).toBe('Ctrl K');
	});
});

describe('copy, cut and the menu key (#98)', () => {
	const inRow = {
		tagName: 'LI',
		closest: (selector: string) => (selector === '[data-file-row]' ? {} : null)
	};

	it('Ctrl+C and Cmd+C copy, Ctrl+X and Cmd+X cut, from the file area', () => {
		expect(press('c', { ctrlKey: true })).toBe('copy');
		expect(press('C', { metaKey: true })).toBe('copy');
		expect(press('x', { ctrlKey: true })).toBe('cut');
		expect(press('x', { metaKey: true, target: inRow as never })).toBe('cut');
	});

	it('are left to the browser in a text field, on a control outside the list, and with Shift or Alt', () => {
		expect(press('c', { ctrlKey: true, target: { tagName: 'INPUT' } })).toBeNull();
		expect(press('x', { ctrlKey: true, target: { tagName: 'TEXTAREA' } })).toBeNull();
		expect(
			press('c', {
				ctrlKey: true,
				target: { tagName: 'BUTTON', closest: () => null } as never
			})
		).toBeNull();
		expect(press('c', { ctrlKey: true, shiftKey: true })).toBeNull();
		expect(press('c', { ctrlKey: true, altKey: true })).toBeNull();
	});

	it('are left to the browser while text is selected on the page, or a dialog is open', () => {
		expect(press('c', { ctrlKey: true, textSelected: true })).toBeNull();
		expect(press('x', { ctrlKey: true, textSelected: true })).toBeNull();
		expect(press('c', { ctrlKey: true, modalOpen: true })).toBeNull();
		// Select all stays the selection's even then: it never copies text.
		expect(press('a', { ctrlKey: true, textSelected: true })).toBe('select-all');
	});

	it('Ctrl+V is not a shortcut: only the paste event has the files', () => {
		expect(press('v', { ctrlKey: true })).toBeNull();
		expect(press('v', { metaKey: true })).toBeNull();
	});

	it('the Menu key and Shift+F10 are not shell shortcuts: the file list takes them', () => {
		expect(press('ContextMenu')).toBeNull();
		expect(press('F10', { shiftKey: true })).toBeNull();
	});

	it('act on the explorer only', () => {
		expect(shortcutApplies('copy', false)).toBe(false);
		expect(shortcutApplies('cut', true)).toBe(true);
	});
});

describe('clipboardEventApplies', () => {
	const base = { onExplorer: true, modalOpen: false, target: { tagName: 'BODY' } };

	it('is true on the explorer, outside fields, menus and dialogs', () => {
		expect(clipboardEventApplies(base)).toBe(true);
	});

	it('is false in a text field: Ctrl+V pastes the text there, nothing else', () => {
		expect(clipboardEventApplies({ ...base, target: { tagName: 'INPUT' } })).toBe(false);
		expect(clipboardEventApplies({ ...base, target: { tagName: 'TEXTAREA' } })).toBe(false);
		expect(
			clipboardEventApplies({ ...base, target: { tagName: 'DIV', isContentEditable: true } })
		).toBe(false);
	});

	it('is false in a field inside a row (the rename field), where the row is the file area', () => {
		const inRow = (tagName: string) => ({
			tagName,
			closest: (selector: string) => (selector === '[data-file-row]' ? {} : null)
		});
		expect(clipboardEventApplies({ ...base, target: inRow('LI') as never })).toBe(true);
		expect(clipboardEventApplies({ ...base, target: inRow('INPUT') as never })).toBe(false);
	});

	it('is false off the explorer, in a dialog, in a menu, and with text selected', () => {
		expect(clipboardEventApplies({ ...base, onExplorer: false })).toBe(false);
		expect(clipboardEventApplies({ ...base, modalOpen: true })).toBe(false);
		expect(clipboardEventApplies({ ...base, textSelected: true })).toBe(false);
		const inMenu = { tagName: 'DIV', closest: (s: string) => (s.includes('menu') ? {} : null) };
		expect(clipboardEventApplies({ ...base, target: inMenu as never })).toBe(false);
	});
});

describe('inFileArea on the list region', () => {
	it('accepts the list region itself, not a control inside it', () => {
		const region = {
			tagName: 'SECTION',
			hasAttribute: (name: string) => name === 'data-file-list'
		};
		expect(inFileArea(region as never)).toBe(true);
		expect(
			inFileArea({
				tagName: 'BUTTON',
				hasAttribute: () => false,
				closest: () => null
			} as never)
		).toBe(false);
	});
});
