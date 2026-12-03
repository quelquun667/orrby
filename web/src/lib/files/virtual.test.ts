import { describe, expect, it } from 'vitest';
import { gridColumns, itemBox, listHeight, mountedIndexes, visibleRange } from './virtual.ts';

describe('gridColumns', () => {
	it('fits as many 164px tiles as auto-fill does, gaps included', () => {
		// 1440 px desktop: the list is about 1150 px wide.
		expect(gridColumns(1150).columns).toBe(6);
		// (164 + 12) * 2 - 12 = 340: exactly two.
		expect(gridColumns(340).columns).toBe(2);
		expect(gridColumns(339).columns).toBe(1);
	});

	it('shares the width between the columns', () => {
		const { columns, columnWidth } = gridColumns(700);
		expect(columns).toBe(4);
		expect(columnWidth * columns + 12 * (columns - 1)).toBeCloseTo(700);
	});

	it('gives one column when the width is unknown', () => {
		expect(gridColumns(0).columns).toBe(1);
		expect(gridColumns(Number.NaN).columns).toBe(1);
	});
});

describe('visibleRange', () => {
	it('draws the rows on screen and one screen on each side', () => {
		// Rows of 50 px, the screen shows 1000..1500: rows 20..30, plus 10 each side.
		const range = visibleRange({
			top: 1000,
			bottom: 1500,
			stride: 50,
			columns: 1,
			count: 10000
		});
		expect(range).toEqual({ start: 10, end: 40 });
	});

	it('stops at both ends of the list', () => {
		expect(visibleRange({ top: 0, bottom: 500, stride: 50, columns: 1, count: 10000 })).toEqual(
			{ start: 0, end: 20 }
		);
		expect(
			visibleRange({ top: 499500, bottom: 500000, stride: 50, columns: 1, count: 10000 })
		).toEqual({ start: 9980, end: 10000 });
	});

	it('counts whole lines of tiles', () => {
		// 4 columns, lines of 100 px, screen 0..300: lines 0..6 (3 on screen, 3 below).
		const range = visibleRange({ top: 0, bottom: 300, stride: 100, columns: 4, count: 1000 });
		expect(range).toEqual({ start: 0, end: 24 });
	});

	it('the last line may be short', () => {
		const range = visibleRange({ top: 0, bottom: 1000, stride: 100, columns: 4, count: 10 });
		expect(range).toEqual({ start: 0, end: 10 });
	});

	it('draws nothing for an empty list or a list out of sight', () => {
		expect(visibleRange({ top: 0, bottom: 500, stride: 50, columns: 1, count: 0 })).toEqual({
			start: 0,
			end: 0
		});
		expect(
			visibleRange({
				top: 9000,
				bottom: 9500,
				stride: 50,
				columns: 1,
				count: 10,
				overscan: 0
			})
		).toEqual({ start: 0, end: 0 });
	});
});

describe('mountedIndexes', () => {
	it('adds the rows to keep, in order, without doubles', () => {
		expect(mountedIndexes({ start: 10, end: 13 }, [500, 2, 11, 500], 1000)).toEqual([
			2, 10, 11, 12, 500
		]);
	});

	it('drops the rows to keep that are not in the list', () => {
		expect(mountedIndexes({ start: 0, end: 2 }, [-1, 5], 3)).toEqual([0, 1]);
	});
});

describe('itemBox and listHeight', () => {
	it('places a tile by its line and its column', () => {
		const layout = { columns: 4, stride: 168, columnWidth: 170, gap: 12 };
		expect(itemBox(0, layout)).toEqual({ top: 0, left: 0 });
		expect(itemBox(5, layout)).toEqual({ top: 168, left: 182 });
	});

	it('places a row under the one before', () => {
		const layout = { columns: 1, stride: 50, columnWidth: 0, gap: 0 };
		expect(itemBox(200, layout)).toEqual({ top: 10000, left: 0 });
	});

	it('the box holds every line, without a gap after the last', () => {
		expect(listHeight(10000, 1, 50, 0)).toBe(500000);
		expect(listHeight(10, 4, 168, 12)).toBe(3 * 168 - 12);
		expect(listHeight(0, 4, 168, 12)).toBe(0);
	});
});
