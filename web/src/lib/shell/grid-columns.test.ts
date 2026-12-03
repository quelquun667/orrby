import { describe, expect, it } from 'vitest';
import { gridColumns } from './keys.ts';

describe('gridColumns, the tolerance of a row', () => {
	it('puts tiles less than 2px below the first one in its row, and no further', () => {
		expect(gridColumns([10, 10.5, 11.9, 40, 40])).toBe(3);
		expect(gridColumns([10, 12, 40])).toBe(1);
		expect(gridColumns([10, 9.5, 8.1, 8])).toBe(3);
	});
});
