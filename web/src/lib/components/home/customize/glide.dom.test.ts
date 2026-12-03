import { afterEach, describe, expect, it, vi } from 'vitest';
import { glide } from './glide.ts';

/*
 * The glide of the home blocks in Customize (glide.ts): each block that was
 * on the page moves from its old place to the new one, and nothing moves
 * for a person who asks for less motion.
 */
let animate = vi.fn();

/** Blocks stacked in DOM order, 100 px apart, as the page draws them. */
function page(ids: string[]): HTMLElement {
	const grid = document.createElement('div');
	for (const id of ids) {
		const el = document.createElement('div');
		el.dataset['block'] = id;
		el.getBoundingClientRect = () => {
			const at = [...grid.children].indexOf(el);
			return { left: 0, top: at * 100, width: 300, height: 80 } as DOMRect;
		};
		el.animate = animate;
		grid.append(el);
	}
	document.body.append(grid);
	return grid;
}

function swap(grid: HTMLElement): void {
	grid.append(grid.firstElementChild as Element);
}

function reduce(on: boolean): void {
	vi.spyOn(window, 'matchMedia').mockImplementation(
		(query) => ({ matches: on && query.includes('reduce'), media: query }) as MediaQueryList
	);
}

afterEach(() => {
	document.body.innerHTML = '';
	animate = vi.fn();
	vi.restoreAllMocks();
});

describe('glide', () => {
	it('moves each block from where it was to where it is', async () => {
		reduce(false);
		const grid = page(['space', 'recent']);
		await glide(() => swap(grid));
		expect(animate).toHaveBeenCalledTimes(2);
		const frames = animate.mock.calls.map((call) => call[0][0].transform);
		// "recent" went up from 100 to 0, "space" down from 0 to 100.
		expect(frames).toEqual([
			'translate(0px, 100px) scale(1, 1)',
			'translate(0px, -100px) scale(1, 1)'
		]);
		expect(animate.mock.calls[0]?.[1]).toMatchObject({ duration: 240 });
	});

	it('leaves a block that did not move alone', async () => {
		reduce(false);
		const grid = page(['space', 'recent']);
		await glide(() => grid.append(document.createElement('div')));
		expect(animate).not.toHaveBeenCalled();
	});

	it('moves nothing when the person asks for less motion, the change still made', async () => {
		reduce(true);
		const grid = page(['space', 'recent']);
		await glide(() => swap(grid));
		expect(animate).not.toHaveBeenCalled();
		expect((grid.firstElementChild as HTMLElement).dataset['block']).toBe('recent');
	});
});
