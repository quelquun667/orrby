import { describe, expect, it } from 'vitest';
import type { HomeResponse } from '#lib/api/types.ts';
import {
	ROTATION_START,
	STACK,
	boxTransform,
	capacityOf,
	categoryOfMime,
	dragRotation,
	homeView,
	legendOrder,
	liftOf,
	shareOf,
	stackLayers,
	stackOrder
} from './model.ts';

const GB = 1024 ** 3;

function home(over: Partial<HomeResponse> = {}): HomeResponse {
	return {
		audience: 'personal',
		usage: { categories: [], usedBytes: 0, quotaBytes: null },
		disk: null,
		spaces: [],
		recent: [],
		...over
	};
}

describe('homeView', () => {
	it('shows the skeleton while loading, the error after a failure', () => {
		expect(homeView('loading', null)).toBe('loading');
		expect(homeView('error', null)).toBe('error');
		// A failed refresh with data from before is still an error to show.
		expect(homeView('error', home())).toBe('error');
	});

	it('is empty on a first launch, ready as soon as something is stored', () => {
		expect(homeView('ready', home())).toBe('empty');
		expect(
			homeView('ready', home({ usage: { categories: [], usedBytes: 1, quotaBytes: 10 } }))
		).toBe('ready');
		expect(
			homeView(
				'ready',
				home({ spaces: [{ id: 3, name: 'Team', kind: 'shared', usedBytes: 4 }] })
			)
		).toBe('ready');
		// Empty team spaces alone are still a first launch.
		expect(
			homeView(
				'ready',
				home({ spaces: [{ id: 3, name: 'Team', kind: 'shared', usedBytes: 0 }] })
			)
		).toBe('empty');
	});
});

describe('capacityOf', () => {
	it('is the quota when there is one, with what is left or passed', () => {
		const usage = { categories: [], usedBytes: 12 * GB, quotaBytes: 50 * GB };
		expect(capacityOf(usage, { totalBytes: 2000 * GB, freeBytes: 900 * GB })).toEqual({
			source: 'quota',
			bytes: 50 * GB,
			freeBytes: 38 * GB,
			overBytes: 0
		});
		expect(capacityOf({ ...usage, usedBytes: 60 * GB }, null)).toEqual({
			source: 'quota',
			bytes: 50 * GB,
			freeBytes: 0,
			overBytes: 10 * GB
		});
	});

	it('is what is used plus the free disk without a quota, nothing on S3', () => {
		const usage = { categories: [], usedBytes: 5 * GB, quotaBytes: null };
		expect(capacityOf(usage, { totalBytes: 100 * GB, freeBytes: 40 * GB })).toEqual({
			source: 'disk',
			bytes: 45 * GB,
			freeBytes: 40 * GB,
			overBytes: 0
		});
		expect(capacityOf(usage, null)).toEqual({
			source: 'none',
			bytes: null,
			freeBytes: null,
			overBytes: 0
		});
	});
});

describe('stackLayers', () => {
	it('draws nothing for 0 bytes, and the glass alone', () => {
		const stack = stackLayers(
			[
				{ id: 'image', bytes: 0 },
				{ id: 'video', bytes: 0 }
			],
			50 * GB
		);
		expect(stack.layers).toEqual([]);
		expect(stack.stackHeight).toBe(0);
		expect(stack.glassHeight).toBe(STACK.maxPx + STACK.gapPx * 2);
		expect(stackLayers([], null).glassHeight).toBeNull();
		// No capacity and nothing stored: no division by zero.
		expect(stackLayers([{ id: 'a', bytes: 0 }], 0)).toEqual({
			layers: [],
			glassHeight: null,
			stackHeight: 0
		});
	});

	it('gives a single category the whole stack without a capacity', () => {
		const stack = stackLayers([{ id: 'image', bytes: 3 * GB }], null);
		expect(stack.layers).toEqual([
			{ id: 'image', bytes: 3 * GB, height: STACK.maxPx, bottom: 0 }
		]);
		expect(stack.glassHeight).toBeNull();
	});

	it('sizes layers by their share of the capacity, bottom to top', () => {
		const stack = stackLayers(
			[
				{ id: 'image', bytes: 10 * GB },
				{ id: 'audio', bytes: 0 },
				{ id: 'video', bytes: 5 * GB }
			],
			100 * GB
		);
		expect(stack.layers.map((l) => [l.id, l.height, l.bottom])).toEqual([
			['image', 15, 0],
			['video', 8, 15 + STACK.gapPx]
		]);
		expect(stack.stackHeight).toBe(15 + STACK.gapPx + 8);
	});

	it('keeps a tiny layer thick enough to hover', () => {
		const stack = stackLayers(
			[
				{ id: 'image', bytes: 1 },
				{ id: 'video', bytes: 99 * GB }
			],
			100 * GB
		);
		expect(stack.layers[0]?.height).toBe(STACK.minPx);
	});

	it('lets the layers rise out of the glass past the quota', () => {
		const stack = stackLayers([{ id: 'video', bytes: 80 * GB }], 40 * GB);
		expect(stack.layers[0]?.height).toBe(STACK.maxPx);
		expect(stack.glassHeight).toBe(STACK.maxPx / 2 + STACK.gapPx * 2);
		expect(stack.glassHeight!).toBeLessThan(stack.stackHeight);
	});
});

describe('liftOf', () => {
	it('raises the active layer and moves those above out of its way', () => {
		expect([0, 1, 2, 3].map((i) => liftOf(i, 1, 16))).toEqual([0, 16, 48, 48]);
		expect([0, 1].map((i) => liftOf(i, -1, 16))).toEqual([0, 0]);
	});

	it('moves nothing with reduced motion', () => {
		expect([0, 1, 2].map((i) => liftOf(i, 1, 16, true))).toEqual([0, 0, 0]);
	});
});

describe('rotation', () => {
	it('turns with a drag and keeps the tilt in bounds', () => {
		expect(dragRotation(ROTATION_START, 20, 0, false)).toEqual({
			turn: ROTATION_START.turn + 10,
			tilt: ROTATION_START.tilt
		});
		expect(dragRotation(ROTATION_START, 0, -1000, false).tilt).toBe(72);
		expect(dragRotation(ROTATION_START, 0, 1000, false).tilt).toBe(38);
	});

	it('never moves with reduced motion', () => {
		const turned = { turn: 130, tilt: 40 };
		expect(dragRotation(turned, 300, 50, true)).toEqual(ROTATION_START);
		expect(boxTransform(ROTATION_START)).toBe('rotateX(58deg) rotateZ(0deg)');
	});
});

describe('categoryOfMime and shareOf', () => {
	it('sorts types the way the server does', () => {
		expect(categoryOfMime('image/heic')).toBe('image');
		expect(categoryOfMime('video/mp4')).toBe('video');
		expect(categoryOfMime('audio/flac')).toBe('audio');
		expect(categoryOfMime('text/plain; charset=utf-8')).toBe('document');
		expect(categoryOfMime('application/pdf')).toBe('document');
		expect(categoryOfMime('application/zip')).toBe('archive');
		expect(categoryOfMime('')).toBe('other');
		expect(categoryOfMime('application/octet-stream')).toBe('other');
	});

	it('gives 0 for an empty whole', () => {
		expect(shareOf(5, 0)).toBe(0);
		expect(shareOf(1, 4)).toBe(0.25);
	});
});

describe('legendOrder and stackOrder', () => {
	const rows = [
		{ id: 'document', bytes: 1 * GB },
		{ id: 'image', bytes: 8 * GB },
		{ id: 'audio', bytes: 0 },
		{ id: 'video', bytes: 20 * GB },
		{ id: 'archive', bytes: 8 * GB }
	];

	it('reads the legend from the largest to the smallest, the empty ones last', () => {
		expect(legendOrder(rows).map((r) => r.id)).toEqual([
			'video',
			'image',
			'archive',
			'document',
			'audio'
		]);
	});

	it('keeps equal sizes in the order they came in', () => {
		expect(legendOrder(rows).map((r) => r.id)).toEqual(
			expect.arrayContaining(['image', 'archive'])
		);
		const order = legendOrder(rows).map((r) => r.id);
		expect(order.indexOf('image')).toBeLessThan(order.indexOf('archive'));
		expect(
			legendOrder([...rows].reverse())
				.map((r) => r.id)
				.slice(1, 3)
		).toEqual(['archive', 'image']);
	});

	it('stacks the largest on top, the first legend row being the top layer', () => {
		const stack = stackLayers(stackOrder(rows), null);
		expect(stack.layers.at(-1)?.id).toBe('video');
		expect(stack.layers.map((l) => l.id).reverse()).toEqual(
			legendOrder(rows)
				.filter((r) => r.bytes > 0)
				.map((r) => r.id)
		);
	});

	it('leaves an empty category out of the stack and does not touch its input', () => {
		const copy = rows.map((r) => ({ ...r }));
		expect(stackOrder(rows).map((r) => r.id)).not.toContain('audio');
		expect(rows).toEqual(copy);
		expect(stackOrder([])).toEqual([]);
		expect(stackOrder([{ id: 'a', bytes: 0 }])).toEqual([]);
	});
});
