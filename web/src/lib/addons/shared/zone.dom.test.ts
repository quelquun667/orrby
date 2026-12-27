import { afterEach, describe, expect, it } from 'vitest';
import { getLocale, setLocale } from '#lib/paraglide/runtime.js';
import { otherZoneNote, utcSeriesNote } from './zone';

describe('otherZoneNote', () => {
	const was = getLocale();
	afterEach(() => setLocale(was, { reload: false }));

	it('says what changing a series written in UTC does, and where it comes from (#135)', () => {
		setLocale('fr', { reload: false });
		expect(utcSeriesNote(false)).toBe(
			'Cette série suit l’heure UTC de l’appareil qui l’a créée. Si vous changez son heure ou sa répétition, elle passera à votre heure locale, sur l’appareil aussi.'
		);
		expect(utcSeriesNote(true)).toBe(
			'Répétée sur l’heure UTC, comme sur l’appareil qui l’a créée.'
		);
		setLocale('en', { reload: false });
		expect(utcSeriesNote(false)).toBe(
			'This series follows the UTC time of the device that created it. If you change its time or how it repeats, it moves to your local time, on the device too.'
		);
		expect(utcSeriesNote(true)).toBe('Repeats on UTC time, as on the device that created it.');
	});

	it('names another zone by its city, and says nothing of the same zone or none', () => {
		setLocale('fr', { reload: false });
		expect(otherZoneNote('America/New_York', 'Europe/Paris')).toBe(
			'Heure de New York (America/New_York)'
		);
		setLocale('en', { reload: false });
		expect(otherZoneNote('Etc/GMT+5', 'Europe/Paris')).toBe('GMT+5 time (Etc/GMT+5)');
		expect(otherZoneNote('Europe/Paris', 'Europe/Paris')).toBeNull();
		expect(otherZoneNote('UTC', 'UTC')).toBeNull();
		expect(otherZoneNote(null, 'Europe/Paris')).toBeNull();
		expect(otherZoneNote(undefined, 'Europe/Paris')).toBeNull();
		expect(otherZoneNote('', 'Europe/Paris')).toBeNull();
	});
});
