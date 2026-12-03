import { describe, expect, it } from 'vitest';
import { waitParts } from './wait.ts';

describe('waitParts', () => {
	it('keeps a short wait in seconds', () => {
		expect(waitParts(24)).toEqual({ minutes: 0, seconds: 24 });
		expect(waitParts(59)).toEqual({ minutes: 0, seconds: 59 });
	});

	it('splits a long wait into minutes and seconds', () => {
		expect(waitParts(60)).toEqual({ minutes: 1, seconds: 0 });
		expect(waitParts(872)).toEqual({ minutes: 14, seconds: 32 });
		expect(waitParts(900)).toEqual({ minutes: 15, seconds: 0 });
	});

	it('never goes negative and rounds up a fraction', () => {
		expect(waitParts(-3)).toEqual({ minutes: 0, seconds: 0 });
		expect(waitParts(0.2)).toEqual({ minutes: 0, seconds: 1 });
	});
});
