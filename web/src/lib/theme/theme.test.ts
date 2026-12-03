import { describe, expect, it } from 'vitest';
import { parsePreference, resolveTheme } from './theme';

describe('parsePreference', () => {
	it('keeps the three known values', () => {
		expect(parsePreference('light')).toBe('light');
		expect(parsePreference('dark')).toBe('dark');
		expect(parsePreference('system')).toBe('system');
	});

	it('falls back to system for anything else', () => {
		for (const value of [null, undefined, '', 'Dark', 'auto', 1, {}]) {
			expect(parsePreference(value)).toBe('system');
		}
	});
});

describe('resolveTheme', () => {
	it('follows the OS only for system', () => {
		expect(resolveTheme('system', true)).toBe('dark');
		expect(resolveTheme('system', false)).toBe('light');
	});

	it('ignores the OS for an explicit choice', () => {
		expect(resolveTheme('light', true)).toBe('light');
		expect(resolveTheme('dark', false)).toBe('dark');
	});
});
