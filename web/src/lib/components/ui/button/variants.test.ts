import { describe, expect, it } from 'vitest';
import { BUTTON_SIZES, BUTTON_VARIANTS, buttonVariants } from './variants.ts';

describe('buttonVariants', () => {
	it('uses the destructive colours only for the destructive variant', () => {
		for (const variant of BUTTON_VARIANTS) {
			const classes = buttonVariants({ variant });
			if (variant === 'destructive') {
				expect(classes).toContain('bg-destructive');
			} else {
				expect(classes).not.toContain('destructive');
			}
		}
	});

	it('defaults to the primary variant at the default size', () => {
		const classes = buttonVariants();
		expect(classes).toContain('bg-primary');
		expect(classes).toContain('h-10');
	});

	it('keeps every size at 44 px or more on touch screens', () => {
		for (const size of BUTTON_SIZES) {
			expect(buttonVariants({ size })).toMatch(/pointer-coarse:(min-h|size)-11/);
		}
	});

	it('gives press feedback and never animates with linear timing', () => {
		const classes = buttonVariants();
		expect(classes).toContain('active:scale-[0.97]');
		expect(classes).not.toContain('linear');
	});
});
