import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import { normalizeLayout } from '#lib/api/mock-v02b.ts';
import type { HomeLayout, HomeTemplate } from '#lib/api/types.ts';
import { HOME_BLOCKS } from '#lib/api/types.ts';
import {
	applyOp,
	canMove,
	countLayoutChanges,
	layoutRequest,
	moveBlock,
	setHidden,
	templateLayout,
	type CustomizeOp
} from './customize.ts';
import { blockSpans, layoutOf, shownBlocks } from './layout.ts';

/*
 * The web app's rules of the home layout against the server's: the shared
 * file internal/api/testdata/home-layout-cases.json is what
 * TestPutHomeLayoutSharedCases sends to the real PUT /home/layout. Here,
 * the requests of Customize must be exactly its bodies, the mock must
 * answer what the server answers, and the page must draw that answer.
 */
interface Case {
	name: string;
	from?: HomeTemplate;
	ops?: CustomizeOp[];
	body: unknown;
	status: number;
	layout?: HomeLayout;
	fields?: Record<string, string>;
}

const cases = (
	JSON.parse(
		readFileSync(
			new URL('../../../../internal/api/testdata/home-layout-cases.json', import.meta.url),
			'utf8'
		)
	) as { cases: Case[] }
).cases;

describe('the shared PUT /home/layout cases', () => {
	it('were read', () => {
		expect(cases.length).toBeGreaterThan(10);
		expect(cases.filter((c) => c.ops).length).toBeGreaterThanOrEqual(4);
	});

	for (const c of cases) {
		it(c.name, () => {
			if (c.ops && c.from) {
				// Customize builds exactly the body the server test sends.
				const layout = c.ops.reduce(applyOp, templateLayout(c.from));
				expect(layoutRequest(layout)).toEqual(c.body);
			}
			if (c.status === 200) {
				expect(normalizeLayout(c.body)).toEqual(c.layout);
				// The page draws the stored layout as the server sends it.
				expect(layoutOf({ audience: 'personal', layout: c.layout })).toEqual(c.layout);
				return;
			}
			let error: unknown;
			try {
				normalizeLayout(c.body);
			} catch (e) {
				error = e;
			}
			expect(error).toBeInstanceOf(ApiError);
			expect((error as ApiError).status).toBe(c.status);
			expect((error as ApiError).fields).toEqual(c.fields);
		});
	}
});

const ids = (l: HomeLayout) => l.blocks.map((b) => `${b.id}${b.hidden ? '-' : ''}`).join(' ');

describe('reading the layout', () => {
	it('uses the audience template when the answer has no layout', () => {
		expect(ids(layoutOf({ audience: 'team' }))).toBe(
			'teamSpaces quota recent favorites space- devices-'
		);
		expect(shownBlocks(layoutOf({ audience: 'personal' }))).toEqual([
			'space',
			'devices',
			'recent',
			'favorites'
		]);
	});

	it('leaves out the ids of a later version and a repeated id', () => {
		const layout = layoutOf({
			audience: 'personal',
			layout: {
				template: 'personal',
				blocks: [
					{ id: 'weather' as never, hidden: false },
					{ id: 'recent', hidden: false },
					{ id: 'recent', hidden: true }
				]
			}
		});
		expect(ids(layout)).toBe('recent');
	});

	it('pairs a wide block with a narrow one, two narrow ones, and never two wide ones', () => {
		const spans = (list: Parameters<typeof blockSpans>[0]) => [...blockSpans(list).values()];
		expect(spans(['space', 'recent', 'favorites'])).toEqual([6, 4, 2]);
		expect(spans(['space', 'devices', 'recent', 'favorites'])).toEqual([4, 2, 4, 2]);
		expect(spans(['devices', 'quota', 'recent'])).toEqual([3, 3, 6]);
		expect(spans(['teamSpaces', 'quota', 'recent', 'favorites'])).toEqual([4, 2, 4, 2]);
		expect(spans(['quota', 'favorites', 'space'])).toEqual([3, 3, 6]);
		expect(spans(['favorites', 'recent', 'quota'])).toEqual([2, 4, 6]);
		expect(spans(['space', 'teamSpaces'])).toEqual([6, 6]);
		expect(spans([])).toEqual([]);
	});
});

describe('changing the layout', () => {
	const personal = templateLayout('personal');

	it('moves past hidden blocks on the page, and among all of them in the phone list', () => {
		const moved = moveBlock(personal, 'favorites', 1);
		expect(ids(moved)).toBe(ids(personal));
		expect(ids(moveBlock(personal, 'favorites', 1, 'all'))).toBe(
			'space devices recent teamSpaces- favorites quota-'
		);
		const shownQuota = setHidden(personal, 'quota', false);
		expect(ids(moveBlock(shownQuota, 'quota', -1))).toBe(
			'space devices recent quota favorites teamSpaces-'
		);
		expect(canMove(personal, 'space', -1)).toBe(false);
		expect(canMove(personal, 'favorites', 1)).toBe(false);
		expect(canMove(personal, 'favorites', 1, 'all')).toBe(true);
		expect(canMove(personal, 'quota', -1)).toBe(false);
		// The layout given is never changed.
		expect(ids(personal)).toBe('space devices recent favorites teamSpaces- quota-');
	});

	it('counts one change per block shown or hidden, one for the order, one for the template', () => {
		expect(countLayoutChanges(personal, personal)).toBe(0);
		expect(countLayoutChanges(personal, moveBlock(personal, 'space', 1))).toBe(1);
		const twice = moveBlock(moveBlock(personal, 'space', 1), 'space', 1);
		expect(countLayoutChanges(personal, twice)).toBe(1);
		expect(countLayoutChanges(personal, moveBlock(twice, 'space', -1))).toBe(1);
		expect(
			countLayoutChanges(personal, moveBlock(moveBlock(twice, 'space', -1), 'space', -1))
		).toBe(0);
		expect(countLayoutChanges(personal, setHidden(personal, 'quota', false))).toBe(1);
		const both = setHidden(setHidden(personal, 'quota', false), 'space', true);
		expect(countLayoutChanges(personal, both)).toBe(2);
		expect(countLayoutChanges(personal, templateLayout('team'))).toBe(1 + 4);
		expect(countLayoutChanges(personal, { ...personal, template: 'team' })).toBe(1);
		expect(HOME_BLOCKS.length).toBe(personal.blocks.length);
	});
});
