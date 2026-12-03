import { describe, expect, it } from 'vitest';
import { contrastRatio, parseHex, relativeLuminance } from './contrast';

describe('contrastRatio', () => {
	it('gives 21 for black on white and 1 for a colour on itself', () => {
		expect(contrastRatio('#000000', '#ffffff')).toBeCloseTo(21, 5);
		expect(contrastRatio('#0e7490', '#0e7490')).toBe(1);
	});

	it('is symmetric', () => {
		expect(contrastRatio('#ffffff', '#0e7490')).toBe(contrastRatio('#0e7490', '#ffffff'));
	});

	it('matches a known value', () => {
		// Grey #767676 is the classic 4.54:1 on white.
		expect(contrastRatio('#767676', '#ffffff')).toBeCloseTo(4.54, 2);
	});
});

describe('parseHex', () => {
	it('reads #rrggbb in any case', () => {
		expect(parseHex('#0E7490')).toEqual([14, 116, 144]);
	});

	it('rejects anything else', () => {
		for (const bad of ['#fff', '0e7490', 'rgb(0 0 0)', '#0e749g']) {
			expect(() => parseHex(bad)).toThrow();
		}
	});
});

describe('relativeLuminance', () => {
	it('is 0 for black and 1 for white', () => {
		expect(relativeLuminance('#000000')).toBe(0);
		expect(relativeLuminance('#ffffff')).toBeCloseTo(1, 10);
	});
});
