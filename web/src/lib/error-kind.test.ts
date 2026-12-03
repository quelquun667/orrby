import { describe, expect, it } from 'vitest';
import { errorKind } from './error-kind.ts';

describe('errorKind', () => {
	it('tells a missing page from a server that does not answer', () => {
		expect(errorKind(404)).toBe('not_found');
		expect(errorKind(500)).toBe('down');
		expect(errorKind(502)).toBe('down');
		expect(errorKind(503)).toBe('down');
		expect(errorKind(0)).toBe('down');
	});

	it('gives a neutral message for the other statuses', () => {
		expect(errorKind(400)).toBe('generic');
		expect(errorKind(403)).toBe('generic');
	});
});
