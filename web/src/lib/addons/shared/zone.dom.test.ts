import { afterEach, describe, expect, it } from 'vitest';
import { getLocale, setLocale } from '#lib/paraglide/runtime.js';
import { otherZoneNote } from './zone';

describe('otherZoneNote', () => {
	const was = getLocale();
	afterEach(() => setLocale(was, { reload: false }));

	it('says the times of a series written in UTC are UTC times (#135)', () => {
		setLocale('fr', { reload: false });
		expect(otherZoneNote('UTC', 'Europe/Paris')).toBe(
			'Heure UTC, comme sur l’appareil qui a créé cette série'
		);
		setLocale('en', { reload: false });
		expect(otherZoneNote('UTC', 'Europe/Paris')).toBe(
			'UTC time, as on the device that created this series'
		);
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
