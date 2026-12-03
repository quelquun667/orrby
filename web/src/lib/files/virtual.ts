/**
 * The windowing of a long file list (issue #174), as pure functions so they
 * are tested without a browser. Above VIRTUAL_MIN rows, the list draws only
 * the rows near the screen (and the few that must stay: the focused one, the
 * selected one, the one being dragged), each placed at its own offset in a
 * box as tall as the whole list.
 */

/**
 * From this many rows on, the list draws only what is near the screen. Low:
 * a folder of 100 rows drawn whole took more than half a second to open on a
 * CPU slowed 4 times (#174); 40 rows are about two screens.
 */
export const VIRTUAL_MIN = 40;

/** The narrowest tile and the gap between tiles (grid-cols minmax(164px,1fr), gap-3). */
export const TILE_MIN = 164;
export const TILE_GAP = 12;

/**
 * The columns of the tile grid in `width` pixels: what CSS repeat(auto-fill,
 * minmax(min, 1fr)) gives, and the width of each column.
 */
export function gridColumns(
	width: number,
	min = TILE_MIN,
	gap = TILE_GAP
): { columns: number; columnWidth: number } {
	if (!(width > 0)) return { columns: 1, columnWidth: min };
	const columns = Math.max(1, Math.floor((width + gap) / (min + gap)));
	return { columns, columnWidth: (width - gap * (columns - 1)) / columns };
}

export interface WindowInput {
	/** The part of the list on screen, in pixels from the top of the list. */
	top: number;
	bottom: number;
	/** The height of one line (a row, or a line of tiles), gap included. */
	stride: number;
	columns: number;
	count: number;
	/** How many screens are drawn beyond the visible part, on each side. */
	overscan?: number;
}

/** The rows to draw, from `start` to `end` (not included). */
export function visibleRange(input: WindowInput): { start: number; end: number } {
	const { top, bottom, stride, columns, count } = input;
	if (count <= 0 || !(stride > 0)) return { start: 0, end: 0 };
	const screen = Math.max(0, bottom - top);
	const margin = screen * (input.overscan ?? 1);
	const lines = Math.ceil(count / columns);
	const firstLine = Math.max(0, Math.floor((top - margin) / stride));
	const lastLine = Math.min(lines, Math.ceil((bottom + margin) / stride));
	if (lastLine <= firstLine) return { start: 0, end: 0 };
	return { start: firstLine * columns, end: Math.min(count, lastLine * columns) };
}

/**
 * The indexes to draw, in order: the range, and the `keep` rows outside it
 * (a row with the focus must stay in the page, or the focus is lost).
 */
export function mountedIndexes(
	range: { start: number; end: number },
	keep: readonly number[],
	count: number
): number[] {
	const out: number[] = [];
	for (let i = range.start; i < range.end; i++) out.push(i);
	const extra = keep.filter(
		(i, at) =>
			i >= 0 && i < count && (i < range.start || i >= range.end) && keep.indexOf(i) === at
	);
	if (extra.length === 0) return out;
	return [...out, ...extra].sort((a, b) => a - b);
}

/** Where row `index` sits in the list box. */
export function itemBox(
	index: number,
	layout: { columns: number; stride: number; columnWidth: number; gap: number }
): { top: number; left: number } {
	const line = Math.floor(index / layout.columns);
	const column = index % layout.columns;
	return {
		top: line * layout.stride,
		left: column * (layout.columnWidth + layout.gap)
	};
}

/** The height of the whole list box: every line but the gap after the last one. */
export function listHeight(count: number, columns: number, stride: number, gap: number): number {
	const lines = Math.ceil(count / Math.max(1, columns));
	return lines === 0 ? 0 : lines * stride - gap;
}
