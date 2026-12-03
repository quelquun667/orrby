import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';
import { errorMessage } from './errors.ts';
import { MAX_NOTE_BYTES, noteBytes } from './view.ts';

describe('the words of the Reminders component', () => {
	it('agree in number and group the thousands, as the Notes ones do', () => {
		expect(m.addon_reminders_impact_reminders({ count: 1 }, { locale: 'fr' })).toBe('1 rappel');
		expect(m.addon_reminders_impact_reminders({ count: 1000 }, { locale: 'fr' })).toMatch(
			/^1\s000\srappels$/u
		);
		expect(m.addon_reminders_impact_reminders({ count: 1 }, { locale: 'en' })).toBe(
			'1 reminder'
		);
		expect(m.addon_reminders_impact_reminders({ count: 1000 }, { locale: 'en' })).toBe(
			'1,000 reminders'
		);
	});

	it('say the link ceiling like Notes does', () => {
		expect(m.reminders_link_too_many({}, { locale: 'fr' })).toBe(
			'Ce rappel a déjà 1 000 liens : déliez-en avant d’en ajouter.'
		);
		expect(m.reminders_link_too_many({}, { locale: 'en' })).toBe(
			'This reminder already has 1,000 links: unlink some before adding more.'
		);
	});

	it('name the note when it is the note that is too long', () => {
		const error = new ApiError(422, 'validation', 'x', { fields: { note: 'too_long' } });
		expect(errorMessage(error)).toBe(m.reminders_error_note_too_long());
		expect(errorMessage(error)).not.toBe(m.reminders_error_invalid());
	});

	it('count the note in bytes, as the server does', () => {
		expect(noteBytes('é')).toBe(2);
		expect(noteBytes('a'.repeat(MAX_NOTE_BYTES))).toBe(MAX_NOTE_BYTES);
	});
});
