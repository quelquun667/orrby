import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { cn } from '#lib/utils.ts';
import { BUTTON_SIZES, BUTTON_VARIANTS, buttonVariants } from './variants.ts';

/*
 * The button is on the first screen of every page, so its styles must not pull
 * tailwind-variants: the full engine carries its own copy of the Tailwind merge
 * (about 11 KiB gzip of the opening budget, PLAN 9.2), and even the lite build
 * carries the variant engine (about 5 KiB). The classes are joined by hand and
 * not merged; the button merges once, in button.svelte, with `cn`. That is
 * only the same result while the variant classes do not conflict with each
 * other, which the second test checks for every variant and size.
 */
const source = readFileSync(new URL('./variants.ts', import.meta.url), 'utf8');

describe('the button styles at the opening of the app', () => {
	it('does not import tailwind-variants, not even its lite build', () => {
		expect(source).not.toMatch(/from 'tailwind-variants/);
	});

	it('has no Tailwind conflict between its own classes', () => {
		for (const variant of BUTTON_VARIANTS) {
			for (const size of BUTTON_SIZES) {
				const classes = buttonVariants({ variant, size });
				expect(cn(classes)).toBe(classes);
			}
		}
	});
});
