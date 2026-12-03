import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { parsePreference, resolveTheme } from './theme';

const script = readFileSync(new URL('../../../static/theme-init.js', import.meta.url), 'utf8');
const BLOCKED = Symbol('storage blocked');

/** Runs static/theme-init.js against a fake page; returns whether <html> got .dark. */
function runInit(stored: string | null | typeof BLOCKED, systemDark: boolean): boolean {
	const classes = new Set<string>();
	const fakeDocument = {
		documentElement: {
			classList: {
				toggle: (name: string, force: boolean) => {
					if (force) classes.add(name);
					else classes.delete(name);
				}
			}
		}
	};
	const fakeStorage = {
		getItem: () => {
			if (stored === BLOCKED) throw new Error('SecurityError');
			return stored;
		}
	};
	const fakeWindow = { matchMedia: () => ({ matches: systemDark }) };
	new Function('localStorage', 'window', 'document', script)(
		fakeStorage,
		fakeWindow,
		fakeDocument
	);
	return classes.has('dark');
}

describe('static/theme-init.js', () => {
	const storedValues = [null, 'light', 'dark', 'system', 'garbage'];

	for (const stored of storedValues) {
		for (const systemDark of [false, true]) {
			it(`matches theme.ts for stored=${stored}, system dark=${systemDark}`, () => {
				const expected = resolveTheme(parsePreference(stored), systemDark) === 'dark';
				expect(runInit(stored, systemDark)).toBe(expected);
			});
		}
	}

	it('follows the system when storage is blocked', () => {
		expect(runInit(BLOCKED, true)).toBe(true);
		expect(runInit(BLOCKED, false)).toBe(false);
	});
});
