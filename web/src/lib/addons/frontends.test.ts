import { describe, expect, it } from 'vitest';
import { FRONTENDS } from './frontends.ts';

describe('FRONTENDS', () => {
	it('gives Notes a screen, a menu label for its entry and a heading in the palette', () => {
		const notes = FRONTENDS.find((f) => f.id === 'notes');
		expect(notes?.screen).toBeTypeOf('function');
		// The server's manifest names this key for the menu entry.
		expect(notes?.menuLabels?.addon_notes_menu?.()).toBeTruthy();
		// Without it, the palette hides the Notes results.
		expect(notes?.searchGroupLabel?.()).toBeTruthy();
	});
});
