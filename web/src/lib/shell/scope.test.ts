import { describe, expect, it } from 'vitest';
import { shortcutApplies, shortcutFor, type KeyLike, type ShellShortcut } from './keys.ts';

/*
 * The home page (`/`) is not the explorer: the file list's keys do nothing
 * there, while Ctrl+K and "?" still work on every page.
 */

function press(key: string, init: Partial<KeyLike> = {}): ShellShortcut | null {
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

const fileListKeys: [string, Partial<KeyLike>][] = [
	['Backspace', {}],
	['ArrowUp', {}],
	['ArrowDown', {}],
	['ArrowLeft', {}],
	['ArrowRight', {}],
	['F2', {}],
	['Delete', {}],
	['Escape', {}],
	['n', {}],
	['u', {}],
	['i', {}],
	['a', { ctrlKey: true }]
];

describe('shortcuts away from the explorer', () => {
	it.each(fileListKeys)('%s does nothing on the home page', (key, init) => {
		const shortcut = press(key, init);
		expect(shortcut).not.toBeNull();
		expect(shortcutApplies(shortcut as ShellShortcut, false)).toBe(false);
	});

	it.each(fileListKeys)('%s works in the explorer', (key, init) => {
		expect(shortcutApplies(press(key, init) as ShellShortcut, true)).toBe(true);
	});

	it('Ctrl+K and ? work on every page', () => {
		for (const onExplorer of [true, false]) {
			expect(
				shortcutApplies(press('k', { ctrlKey: true }) as ShellShortcut, onExplorer)
			).toBe(true);
			expect(
				shortcutApplies(press('?', { shiftKey: true }) as ShellShortcut, onExplorer)
			).toBe(true);
		}
	});

	it('a key typed in a field or under a dialog of the home page is no shortcut', () => {
		expect(press('Backspace', { target: { tagName: 'INPUT' } })).toBeNull();
		expect(press('?', { modalOpen: true })).toBeNull();
		expect(press('k', { ctrlKey: true, modalOpen: true })).toBeNull();
	});
});
