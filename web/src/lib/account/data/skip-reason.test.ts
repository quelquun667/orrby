import { describe, expect, it } from 'vitest';
import { skipReasonText } from './text';

describe('skipReasonText', () => {
	it('says in words an element skipped for a date out of 1900 to 2999 (#68)', () => {
		const text = skipReasonText('out_of_range');
		expect(text).not.toBe('out_of_range');
		expect(text).toMatch(/1900/);
		expect(text).toMatch(/2999/);
	});
});
