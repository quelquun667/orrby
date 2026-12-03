import { describe, expect, it } from 'vitest';
import { MIN_SHARE, mapItems, neighbour, squarify, type TreemapRect } from './treemap.ts';

const EPS = 1e-6;
const area = (r: TreemapRect) => r.w * r.h;
const items = (...values: number[]) => values.map((value, i) => ({ id: `i${i}`, value }));

/** The overlap of two rectangles, as an area. */
function overlap(a: TreemapRect, b: TreemapRect): number {
	const w = Math.min(a.x + a.w, b.x + b.w) - Math.max(a.x, b.x);
	const h = Math.min(a.y + a.h, b.y + b.h) - Math.max(a.y, b.y);
	return w > 0 && h > 0 ? w * h : 0;
}

const CASES: [string, number[], number, number][] = [
	['one item', [5], 400, 300],
	['two equal items', [10, 10], 400, 300],
	['a spread of sizes', [600, 300, 200, 150, 90, 40, 20, 5, 1], 960, 360],
	['a phone box', [90, 80, 70, 60, 50, 40, 30, 20, 10], 358, 360],
	['one giant and crumbs', [1_000_000, 3, 2, 1], 700, 300],
	['many equal items', Array.from({ length: 37 }, () => 7), 800, 320],
	['a tall box', [5, 4, 3, 2, 1], 100, 900]
];

describe('squarify', () => {
	it.each(CASES)('gives each size an area proportional to it: %s', (_name, values, w, h) => {
		const rects = squarify(items(...values), w, h);
		const total = values.reduce((s, v) => s + v, 0);
		expect(rects).toHaveLength(values.length);
		for (const [i, value] of values.entries()) {
			const rect = rects.find((r) => r.id === `i${i}`)!;
			expect(area(rect)).toBeCloseTo((value / total) * w * h, 4);
		}
	});

	it.each(CASES)('fills the box without overlaps: %s', (_name, values, w, h) => {
		const rects = squarify(items(...values), w, h);
		expect(rects.reduce((sum, r) => sum + area(r), 0)).toBeCloseTo(w * h, 3);
		for (const r of rects) {
			expect(r.x).toBeGreaterThanOrEqual(-EPS);
			expect(r.y).toBeGreaterThanOrEqual(-EPS);
			expect(r.x + r.w).toBeLessThanOrEqual(w + EPS);
			expect(r.y + r.h).toBeLessThanOrEqual(h + EPS);
		}
		for (let i = 0; i < rects.length; i += 1)
			for (let j = i + 1; j < rects.length; j += 1)
				expect(overlap(rects[i], rects[j])).toBeLessThan(1e-4);
	});

	it('lays the biggest first and keeps a tie in the order given', () => {
		const rects = squarify(items(1, 9, 5, 5), 100, 100);
		expect(rects.map((r) => r.id)).toEqual(['i1', 'i2', 'i3', 'i0']);
	});

	it('keeps the rectangles of a regular case close to squares', () => {
		const rects = squarify(items(...Array.from({ length: 12 }, () => 10)), 800, 600);
		for (const r of rects) expect(Math.max(r.w / r.h, r.h / r.w)).toBeLessThan(2);
	});

	it('gives no rectangle to a zero, negative or non-finite size', () => {
		const rects = squarify(items(10, 0, -5, Number.NaN, Infinity, 30), 400, 200);
		expect(rects.map((r) => r.id).sort()).toEqual(['i0', 'i5']);
		expect(rects.reduce((sum, r) => sum + area(r), 0)).toBeCloseTo(400 * 200, 3);
	});

	it('returns nothing when nothing has a size or the box has none', () => {
		expect(squarify([], 400, 200)).toEqual([]);
		expect(squarify(items(0, 0), 400, 200)).toEqual([]);
		expect(squarify(items(1, 2), 0, 200)).toEqual([]);
		expect(squarify(items(1, 2), 400, -1)).toEqual([]);
		expect(squarify(items(1, 2), Number.NaN, 200)).toEqual([]);
	});

	it('keeps a very small size as a real, if tiny, rectangle', () => {
		const rects = squarify(items(1e12, 1), 960, 360);
		const tiny = rects.find((r) => r.id === 'i1')!;
		expect(area(tiny)).toBeGreaterThan(0);
		expect(area(tiny) / ((960 * 360) / (1e12 + 1))).toBeCloseTo(1, 2); // the box is filled to the last pixel, so the crumb takes the rounding
	});

	it('gives the same answer for the same input, and does not touch it', () => {
		const input = items(600, 300, 200, 150, 90, 40, 20, 5, 1);
		const before = JSON.stringify(input);
		const first = squarify(input, 960, 360);
		const second = squarify(input, 960, 360);
		expect(second).toEqual(first);
		expect(JSON.stringify(input)).toBe(before);
	});

	it('scales with the box: the shares of the area stay', () => {
		const small = squarify(items(5, 3, 2), 100, 50);
		const big = squarify(items(5, 3, 2), 1000, 500);
		for (const [i, r] of small.entries())
			expect(area(big[i]) / (1000 * 500)).toBeCloseTo(area(r) / (100 * 50), 9);
	});
});

describe('mapItems', () => {
	const node = (name: string, totalBytes: number) => ({ name, totalBytes });

	it('leaves out the empty ones and sorts the biggest first', () => {
		const { shown, left } = mapItems([node('a', 10), node('empty', 0), node('b', 90)]);
		expect(shown.map((n) => n.name)).toEqual(['b', 'a']);
		expect(left).toBe(0);
	});

	it('counts what is under the minimum share and leaves it to the list', () => {
		const small = Math.floor(1_000_000 * MIN_SHARE) - 1;
		const { shown, left } = mapItems([node('big', 1_000_000), node('dust', small)]);
		expect(shown.map((n) => n.name)).toEqual(['big']);
		expect(left).toBe(1);
	});

	it('keeps an item that is exactly at the minimum share', () => {
		const { shown } = mapItems([node('big', 996), node('edge', 4)], 0.004);
		expect(shown.map((n) => n.name)).toEqual(['big', 'edge']);
	});

	it('always keeps the biggest, even when alone and tiny', () => {
		expect(mapItems([node('only', 1)], 0.5).shown).toHaveLength(1);
		expect(mapItems([])).toEqual({ shown: [], left: 0 });
		expect(mapItems([node('zero', 0)])).toEqual({ shown: [], left: 0 });
	});
});

describe('neighbour', () => {
	// Two columns: a tall one on the left, two stacked on the right.
	const rects: TreemapRect[] = [
		{ id: 'big', x: 0, y: 0, w: 50, h: 100 },
		{ id: 'top', x: 50, y: 0, w: 50, h: 60 },
		{ id: 'bottom', x: 50, y: 60, w: 50, h: 40 }
	];

	it('moves to the rectangle on that side', () => {
		expect(neighbour(rects, 'big', 'right')).toBe('top');
		expect(neighbour(rects, 'top', 'left')).toBe('big');
		expect(neighbour(rects, 'top', 'down')).toBe('bottom');
		expect(neighbour(rects, 'bottom', 'up')).toBe('top');
	});

	it('stays where it is when there is nothing on that side', () => {
		expect(neighbour(rects, 'big', 'left')).toBe('big');
		expect(neighbour(rects, 'top', 'right')).toBe('top');
		expect(neighbour(rects, 'bottom', 'right')).toBe('bottom');
		expect(neighbour(rects, 'top', 'up')).toBe('top');
	});

	it('reaches every rectangle of a real layout from the first one', () => {
		const layout = squarify(items(600, 300, 200, 150, 90, 40, 20, 5, 1), 960, 360);
		const seen = new Set([layout[0].id]);
		const queue = [layout[0].id];
		while (queue.length) {
			const id = queue.shift()!;
			for (const d of ['left', 'right', 'up', 'down'] as const) {
				const next = neighbour(layout, id, d);
				if (!seen.has(next)) {
					seen.add(next);
					queue.push(next);
				}
			}
		}
		expect(seen.size).toBe(layout.length);
	});

	it('falls back on the first rectangle for an unknown id', () => {
		expect(neighbour(rects, 'nope', 'right')).toBe('big');
		expect(neighbour([], 'nope', 'right')).toBe('nope');
	});
});
