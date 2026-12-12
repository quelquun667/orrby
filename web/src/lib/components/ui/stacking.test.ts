import { describe, expect, it } from 'vitest';
import dialogContent from './dialog/dialog-content.svelte?raw';
import dialogOverlay from './dialog/dialog-overlay.svelte?raw';
import dropdownContent from './dropdown-menu/dropdown-menu-content.svelte?raw';
import dropdownSub from './dropdown-menu/dropdown-menu-sub-content.svelte?raw';
import contextContent from './context-menu/context-menu-content.svelte?raw';
import contextSub from './context-menu/context-menu-sub-content.svelte?raw';
import sheetContent from './sheet/sheet-content.svelte?raw';

/*
 * The layers, from the ground: the sheet (z-50), the dialogs asked from it
 * (z-60), then the menus opened from a dialog (z-70). jsdom has no layout, so
 * the order is read from the `z-N` class each layer carries.
 */
const z = (source: string): number => {
	const found = [...source.matchAll(/(?:^|[\s'"`])z-(\d+)(?=[\s'"`])/g)].map((match) =>
		Number(match[1])
	);
	expect(found.length, 'a z-N class').toBeGreaterThan(0);
	return Math.max(...found);
};

describe('the stacking of the layers', () => {
	it('puts a dialog and its backdrop above the sheet', () => {
		expect(z(dialogContent)).toBeGreaterThan(z(sheetContent));
		expect(z(dialogOverlay)).toBeGreaterThan(z(sheetContent));
		expect(z(dialogContent)).toBe(z(dialogOverlay));
	});

	it('keeps a menu opened from a dialog above that dialog (menus and sub-menus)', () => {
		for (const menu of [dropdownContent, dropdownSub, contextContent, contextSub]) {
			expect(z(menu)).toBeGreaterThan(z(dialogContent));
		}
	});
});
