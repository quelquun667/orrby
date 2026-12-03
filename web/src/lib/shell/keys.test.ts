import { describe, expect, it } from 'vitest';
import { isTyping, searchHint, shortcutApplies, shortcutFor, type KeyLike } from './keys.ts';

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
