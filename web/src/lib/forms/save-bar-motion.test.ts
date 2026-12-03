import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

describe('the save bar and reduced motion', () => {
	const source = readFileSync(new URL('./SaveBar.svelte', import.meta.url), 'utf8');

	it('pulses when the bar draws the eye', () => {
		expect(source).toMatch(/\[data-attention\]\s*\{[^}]*animation: save-bar-attention/);
	});

	it('plays no animation when the person asked for less motion', () => {
		expect(source).toMatch(
			/prefers-reduced-motion: reduce\)\s*\{\s*\[data-slot='save-bar'\]\[data-attention\]\s*\{\s*animation: none/
		);
	});
});
