import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import StackBox, { type StackRow } from './StackBox.svelte';

/*
 * Every layer of the box has the same footprint (same width, same position
 * across), whatever its rank: the box is a straight column, not a pyramid.
 */
const GB = 1024 ** 3;

function row(id: string, bytes: number): StackRow {
	return { id, label: id, bytes, color: '#0e7490', size: `${bytes / GB} GB`, percent: '' };
}

// Eight layers: more than the old inset cap (six), so every rank is covered.
const ROWS = Array.from({ length: 8 }, (_, i) => row(`kind-${i}`, (i + 1) * GB));

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
});

function draw(capacity: number | null) {
	mounted.push(
		mount(StackBox, {
			target: document.body,
			props: {
				title: 'Space',
				hint: '',
				legendLabel: 'Categories',
				rows: ROWS,
				capacity,
				tag: 'tag',
				figure: () => ({ big: '', sub: '' })
			}
		})
	);
	flushSync();
}

/** The footprint of a drawn box: left, top, width and height as written in its style. */
function footprint(slab: HTMLElement) {
	return {
		left: slab.style.left,
		top: slab.style.top,
		width: slab.style.width,
		height: slab.style.height
	};
}

describe('StackBox width', () => {
	it('draws every layer with the same width and the same horizontal position', () => {
		draw(null);
		const layers = [...document.querySelectorAll<HTMLElement>('.slab[data-layer]')];
		expect(layers).toHaveLength(8);
		const first = footprint(layers[0]!);
		expect(first.width).toBe('160px');
		expect(first.height).toBe('160px');
		for (const layer of layers) expect(footprint(layer)).toEqual(first);
	});

	it('keeps the footprint when a layer is lit up', () => {
		draw(null);
		const buttons = document.querySelectorAll<HTMLButtonElement>('ul[aria-label] button');
		buttons[3]?.dispatchEvent(new PointerEvent('pointerenter'));
		flushSync();
		const layers = [...document.querySelectorAll<HTMLElement>('.slab[data-layer]')];
		expect(layers.some((layer) => layer.classList.contains('on'))).toBe(true);
		const first = footprint(layers[0]!);
		for (const layer of layers) expect(footprint(layer)).toEqual(first);
	});

	it('draws the layers on the footprint of the plate', () => {
		draw(40 * GB);
		const layer = document.querySelector<HTMLElement>('.slab[data-layer]')!;
		const plate = document.querySelector<HTMLElement>('.slab.plate')!;
		// The plate takes its 160 px square from the stylesheet; the layers state it.
		expect(footprint(plate)).toEqual({ left: '', top: '', width: '', height: '' });
		expect(footprint(layer)).toEqual({ left: '', top: '', width: '160px', height: '160px' });
	});
});
