import { normalize } from './catalog.ts';

/*
 * The parts of a text around what a search found, so the catalogue can put the
 * found words in a <mark>. The search ignores accents and case (`normalize`),
 * so the match is looked for in the normalized text and mapped back to the
 * letters the person reads.
 */

export interface TextPart {
	text: string;
	/** True for the part the search found. */
	hit: boolean;
}

/** `text` cut into parts, the first place where `query` appears marked as a hit; one plain part without a match or without a query. */
export function highlightParts(text: string, query: string): TextPart[] {
	const wanted = normalize(query.trim());
	if (wanted === '') return [{ text, hit: false }];
	const letters = Array.from(text);
	let flat = '';
	// For each character of the normalized text, the letter of `text` it comes from.
	const origin: number[] = [];
	letters.forEach((letter, index) => {
		const piece = normalize(letter);
		for (let i = 0; i < piece.length; i++) origin.push(index);
		flat += piece;
	});
	const at = flat.indexOf(wanted);
	if (at < 0) return [{ text, hit: false }];
	const first = origin[at];
	const last = origin[at + wanted.length - 1];
	const parts: TextPart[] = [];
	const before = letters.slice(0, first).join('');
	const found = letters.slice(first, last + 1).join('');
	const after = letters.slice(last + 1).join('');
	if (before !== '') parts.push({ text: before, hit: false });
	parts.push({ text: found, hit: true });
	if (after !== '') parts.push({ text: after, hit: false });
	return parts;
}
