import { describe, expect, it } from 'vitest';
import en from '../../../messages/en.json';
import fr from '../../../messages/fr.json';

/*
 * The texts of the server's time zone (1.15, #168): the same keys in both
 * languages, and none of the jargon the people who read them do not know.
 */
const keys = (messages: Record<string, unknown>) =>
	Object.keys(messages).filter(
		(key) => /^serverzone_/.test(key) || /^backup_auto_(zone|next)/.test(key)
	);

describe('the texts of the server time', () => {
	it('has the same keys in French and in English', () => {
		expect(keys(fr).sort()).toEqual(keys(en).sort());
		expect(keys(fr).length).toBeGreaterThan(20);
	});

	it('never says IANA or TZ to the reader', () => {
		for (const [lang, messages] of [
			['fr', fr],
			['en', en]
		] as const) {
			for (const key of keys(messages)) {
				const text = String((messages as Record<string, unknown>)[key]);
				expect(text, `${lang}: ${key}`).not.toMatch(/\bIANA\b|\bTZ\b|\btz\b/);
			}
		}
	});
});
