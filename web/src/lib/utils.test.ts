import { describe, expect, it } from 'vitest';
import { cn } from './utils.ts';

describe('cn', () => {
	it('joins class names and drops falsy values', () => {
		expect(cn('a', false, undefined, null, 'b', ['c'], { d: true, e: false })).toBe('a b c d');
	});

	it('lets the last conflicting utility win', () => {
		expect(cn('px-2 px-4')).toBe('px-4');
		expect(cn('bg-primary hover:bg-accent', 'bg-secondary')).toBe(
			'hover:bg-accent bg-secondary'
		);
	});

	it('knows the Orrby shadow and easing names', () => {
		expect(cn('shadow-raised', 'shadow-overlay')).toBe('shadow-overlay');
		expect(cn('ease-out', 'ease-spring')).toBe('ease-spring');
	});

	it('does not confuse a text size with a text colour', () => {
		expect(cn('text-sm text-muted-foreground')).toBe('text-sm text-muted-foreground');
		expect(cn('text-sm', 'text-lg')).toBe('text-lg');
	});
});
