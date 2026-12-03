import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

type Messages = Record<string, unknown>;

function load(locale: string): Messages {
	const url = new URL(`../../../messages/${locale}.json`, import.meta.url);
	const messages = JSON.parse(readFileSync(url, 'utf8')) as Messages;
	delete messages.$schema;
	return messages;
}

const en = load('en');
const fr = load('fr');

/** The variables a message uses: `{name}` in text, `input name` in variants. */
function variables(message: unknown): string[] {
	if (typeof message === 'string') {
		return [...message.matchAll(/(?<!\\)\{(\w+)/g)].map((match) => match[1]).sort();
	}
	const [complex] = message as { declarations: string[] }[];
	return complex.declarations
		.filter((declaration) => declaration.startsWith('input '))
		.map((declaration) => declaration.slice('input '.length))
		.sort();
}

/** Every text of a message, plural variants included. */
const texts = (value: unknown): string[] =>
	typeof value === 'string'
		? [value]
		: value && typeof value === 'object'
			? Object.values(value).flatMap(texts)
			: [];

describe('messages', () => {
	it('has the same keys in English and French', () => {
		expect(Object.keys(fr).sort()).toEqual(Object.keys(en).sort());
	});

	it.each(Object.keys(en))('%s uses the same variables in both languages', (key) => {
		expect(variables(fr[key])).toEqual(variables(en[key]));
	});

	it('writes the French apostrophe typographically (#298)', () => {
		const straight = Object.entries(fr).filter(([, value]) =>
			texts(value).some((text) => text.includes("'"))
		);
		expect(straight.map(([key]) => key)).toEqual([]);
	});

	it('keeps French punctuation on its word with a non-breaking space (#328)', () => {
		// Inside « » and before : ; ! ? a plain space lets a line break between
		// a word and its punctuation: U+00A0 is used instead.
		const loose = Object.entries(fr).filter(([, value]) =>
			texts(value).some((text) => /« | »| [:;!?]/.test(text))
		);
		expect(loose.map(([key]) => key)).toEqual([]);
	});

	it('has no empty translation', () => {
		for (const [key, value] of [...Object.entries(en), ...Object.entries(fr)]) {
			if (typeof value === 'string') expect(value.trim(), key).not.toBe('');
		}
	});
});
