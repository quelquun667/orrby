import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import StackBox, { type StackRow } from './StackBox.svelte';

/*
 * The largest category is the top layer of the box and the first row of the
 * legend; hovering a row still lifts its own layer.
 */
const GB = 1024 ** 3;

function row(id: string, bytes: number): StackRow {
	return { id, label: id, bytes, color: '#0e7490', size: `${bytes / GB} GB`, percent: '' };
}

// Small first, large last, so the old order would put the large one at the bottom.
const ROWS = [row('document', 1 * GB), row('image', 5 * GB), row('video', 20 * GB)];

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
});

function draw(rows: StackRow[]) {
	mounted.push(
		mount(StackBox, {
			target: document.body,
			props: {
				title: 'Space',
				hint: '',
				legendLabel: 'Categories',
				rows,
				capacity: null,
				tag: 'tag',
				figure: () => ({ big: '', sub: '' })
			}
		})
	);
	flushSync();
}

/** The z of a drawn layer (its translateZ). */
function zOf(id: string): number {
	const slab = document.querySelector<HTMLElement>(`.slab[data-layer="${id}"]`);
	const match = /translateZ\((-?[\d.]+)px\)/.exec(slab?.getAttribute('style') ?? '');
	return Number(match?.[1]);
}

const legendIds = () =>
	[...document.querySelectorAll('ul[aria-label] button')].map(
		(b) => b.querySelector('span.truncate')?.textContent
	);

describe('StackBox order', () => {
	it('draws the largest layer highest and lists it first', () => {
		draw(ROWS);
		expect(zOf('video')).toBeGreaterThan(zOf('image'));
		expect(zOf('image')).toBeGreaterThan(zOf('document'));
		expect(legendIds()).toEqual(['video', 'image', 'document']);
	});

	it('hovering the first row lifts the top layer and the tab order follows the legend', () => {
		draw(ROWS);
		const before = zOf('document');
		const buttons = document.querySelectorAll<HTMLButtonElement>('ul[aria-label] button');
		buttons[0]?.dispatchEvent(new PointerEvent('pointerenter'));
		flushSync();
		expect(document.querySelector('.slab[data-layer="video"]')?.classList.contains('on')).toBe(
			true
		);
		expect(zOf('video')).toBeGreaterThan(zOf('image'));
		// The layers below the active one do not move.
		expect(zOf('document')).toBe(before);
	});

	it('lists a team space with nothing in it last and draws no layer for it', () => {
		draw([row('empty', 0), ...ROWS]);
		expect(legendIds()).toEqual(['video', 'image', 'document', 'empty']);
		expect(document.querySelector('.slab[data-layer="empty"]')).toBeNull();
	});
});
