import { describe, expect, it } from 'vitest';
import { highlightParts } from './highlight.ts';

describe('highlightParts', () => {
	it('marks the first place the query appears, whatever the case and the accents', () => {
		expect(highlightParts('Synchronisation de l’agenda', 'SYNC')).toEqual([
			{ text: 'Sync', hit: true },
			{ text: 'hronisation de l’agenda', hit: false }
		]);
		expect(highlightParts('Vos événements', 'evenements')).toEqual([
			{ text: 'Vos ', hit: false },
			{ text: 'événements', hit: true }
		]);
		expect(highlightParts('Agenda', 'événement')).toEqual([{ text: 'Agenda', hit: false }]);
	});

	it('keeps the whole text when the query is empty or absent from it', () => {
		expect(highlightParts('Notes', '')).toEqual([{ text: 'Notes', hit: false }]);
		expect(highlightParts('Notes', '   ')).toEqual([{ text: 'Notes', hit: false }]);
		expect(highlightParts('Notes', 'zzz')).toEqual([{ text: 'Notes', hit: false }]);
	});

	it('maps the match back across letters that change when normalized', () => {
		expect(highlightParts('İstanbul', 'stan')).toEqual([
			{ text: 'İ', hit: false },
			{ text: 'stan', hit: true },
			{ text: 'bul', hit: false }
		]);
	});
});
