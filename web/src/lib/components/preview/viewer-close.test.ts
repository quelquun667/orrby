import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

/*
 * Closing the viewer shows the page under it at the next frame: the black
 * ground fades in but has no exit animation (bits-ui keeps a closing dialog
 * mounted until its animation ends, which was 120 ms of black after Escape).
 */
const viewer = readFileSync(new URL('./Viewer.svelte', import.meta.url), 'utf8');
const content = /<DialogPrimitive\.Content[\s\S]*?class="([^"]*)"/.exec(viewer)?.[1] ?? '';

describe('the viewer ground', () => {
	it('finds its classes', () => {
		expect(content).toContain('bg-black');
	});

	it('fades in when open and has no animation when closed', () => {
		expect(content).toContain('data-[state=open]:animate-[ui-fade-in');
		// The fade class animates both ways, wherever it sits in the list.
		expect(content.split(/\s+/)).not.toContain('ui-fade');
		expect(content).not.toMatch(/state=closed/);
	});
});
