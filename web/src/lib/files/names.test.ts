import { describe, expect, it } from 'vitest';
import { NAME_MAX_BYTES, validateName } from './names.ts';

describe('validateName', () => {
	it.each([
		['rapport.pdf', null],
		['Photos de l’été 2026', null],
		['.env', null],
		['a..b', null],
		['日本語のファイル.txt', null],
		['a'.repeat(NAME_MAX_BYTES), null],
		['', 'required'],
		['a'.repeat(NAME_MAX_BYTES + 1), 'too_long'],
		['é'.repeat(128), 'too_long'],
		['.', 'invalid'],
		['..', 'invalid'],
		['a/b', 'invalid'],
		['a\u0000b', 'invalid'],
		['a\nb', 'invalid'],
		['a\u007fb', 'invalid'],
		['a\u0085b', 'invalid'],
		[' lead', 'invalid'],
		['trail ', 'invalid'],
		['bad\ud800', 'invalid'],
		// Format characters (Unicode Cf) are invisible: they let a name fake
		// its extension or hide a difference.
		['photo 😀.png', null],
		['invoice\u202Etxt.exe', 'invalid'],
		['a\u2066b', 'invalid'],
		['a\u200Bb', 'invalid'],
		// The joiners stay allowed: emoji and some scripts need them.
		['famille 👨\u200D👩\u200D👧.jpg', null],
		['می\u200Cخواهم.txt', null],
		['a\u2060b', 'invalid'],
		['\uFEFFbom', 'invalid'],
		['a\u00ADb', 'invalid'],
		['tag\u{E0041}', 'invalid']
	])('%j is %s', (name, expected) => {
		expect(validateName(name)).toBe(expected);
	});
});
