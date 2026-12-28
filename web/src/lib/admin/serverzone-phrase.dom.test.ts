import { afterEach, describe, expect, it } from 'vitest';
import { getLocale, setLocale } from '#lib/paraglide/runtime.js';
import { zonePhrase } from './serverzone-phrase.ts';

/* How a zone is said after "the time of" (1.15, #168, review): the elisions of French. */
const before = getLocale();
afterEach(() => setLocale(before, { reload: false }));

describe('zonePhrase', () => {
	it('says de, d’ and the aspirated h of French', () => {
		setLocale('fr', { reload: false });
		expect(zonePhrase('Europe/Paris')).toBe('de Paris');
		expect(zonePhrase('Pacific/Auckland')).toBe('d’Auckland');
		expect(zonePhrase('Asia/Hong_Kong')).toBe('de Hong Kong');
		expect(zonePhrase('Asia/Ho_Chi_Minh')).toBe('de Ho Chi Minh');
	});

	it('says UTC as it is, for Etc/UTC too', () => {
		setLocale('fr', { reload: false });
		expect(zonePhrase('Etc/UTC')).toBe('UTC');
		expect(zonePhrase('UTC')).toBe('UTC');
	});
});
