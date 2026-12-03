/*
 * The layout of the folder map on the Storage page: a squarified treemap
 * (Bruls, Huizing and van Wijk), pure and deterministic. The same sizes in
 * the same order always give the same rectangles, so a redraw never shuffles
 * what the eye has learned.
 */

export interface TreemapInput {
	id: string;
	/** A size in bytes. Zero, negative and non-finite sizes get no rectangle. */
	value: number;
}

export interface TreemapRect {
	id: string;
	x: number;
	y: number;
	w: number;
	h: number;
}

/** The part of the map under which an item is left to the list (0.3 %). */
export const MIN_SHARE = 0.003;

const sizeOf = (value: number) => (Number.isFinite(value) && value > 0 ? value : 0);

/**
 * Cuts a `width` x `height` box into one rectangle per positive size, each
 * with an area proportional to its size, the biggest first. The rectangles
 * do not overlap and together fill the box. Equal sizes keep the order given.
 */
export function squarify(
	items: readonly TreemapInput[],
	width: number,
	height: number
): TreemapRect[] {
	if (!(width > 0) || !(height > 0)) return [];
	const kept = items
		.map((item, index) => ({ id: item.id, value: sizeOf(item.value), index }))
		.filter((item) => item.value > 0)
		.sort((a, b) => b.value - a.value || a.index - b.index);
	const total = kept.reduce((sum, item) => sum + item.value, 0);
	if (total === 0) return [];

	const scale = (width * height) / total;
	const rest = kept.map((item) => ({ id: item.id, area: item.value * scale }));
	const out: TreemapRect[] = [];
	let x = 0;
	let y = 0;
	let w = width;
	let h = height;

	// The worst aspect ratio of a row laid along a side of this length.
	const worst = (areas: readonly number[], side: number) => {
		const sum = areas.reduce((s, a) => s + a, 0);
		const max = Math.max(...areas);
		const min = Math.min(...areas);
		return Math.max((side * side * max) / (sum * sum), (sum * sum) / (side * side * min));
	};

	let start = 0;
	while (start < rest.length) {
		const side = Math.min(w, h);
		let end = start + 1;
		let areas = [rest[start].area];
		while (end < rest.length) {
			const next = [...areas, rest[end].area];
			if (worst(next, side) > worst(areas, side)) break;
			areas = next;
			end += 1;
		}
		const row = rest.slice(start, end);
		const sum = areas.reduce((s, a) => s + a, 0);
		const last = end === rest.length;
		if (w >= h) {
			// A column on the left, as wide as its area needs (what is left for the last).
			const colW = last ? w : sum / h;
			let cy = y;
			row.forEach((r, i) => {
				const rh = i === row.length - 1 ? y + h - cy : r.area / colW;
				out.push({ id: r.id, x, y: cy, w: colW, h: rh });
				cy += rh;
			});
			x += colW;
			w -= colW;
		} else {
			// A row on top, as high as its area needs (what is left for the last).
			const rowH = last ? h : sum / w;
			let cx = x;
			row.forEach((r, i) => {
				const rw = i === row.length - 1 ? x + w - cx : r.area / rowH;
				out.push({ id: r.id, x: cx, y, w: rw, h: rowH });
				cx += rw;
			});
			y += rowH;
			h -= rowH;
		}
		start = end;
	}
	return out;
}

/**
 * What the map draws out of a folder's children: the items with a size, the
 * biggest first, and how many were left out because each would be under
 * `minShare` of the whole (too small to see or to aim at; the list holds them).
 */
export function mapItems<T extends { totalBytes: number }>(
	items: readonly T[],
	minShare = MIN_SHARE
): { shown: T[]; left: number } {
	const sized = items
		.map((item, index) => ({ item, index, bytes: sizeOf(item.totalBytes) }))
		.filter((entry) => entry.bytes > 0)
		.sort((a, b) => b.bytes - a.bytes || a.index - b.index);
	const total = sized.reduce((sum, entry) => sum + entry.bytes, 0);
	const shown = sized.filter((entry, i) => i === 0 || entry.bytes / total >= minShare);
	return { shown: shown.map((entry) => entry.item), left: sized.length - shown.length };
}

export type Direction = 'left' | 'right' | 'up' | 'down';

/**
 * The rectangle an arrow key moves to from `from`: among those whose centre
 * lies on that side, the nearest, counting a sideways gap double so that the
 * key keeps to its row or column. `from` itself when there is none.
 */
export function neighbour(
	rects: readonly TreemapRect[],
	from: string,
	direction: Direction
): string {
	const here = rects.find((r) => r.id === from);
	if (!here) return rects[0]?.id ?? from;
	const cx = here.x + here.w / 2;
	const cy = here.y + here.h / 2;
	let best = from;
	let bestScore = Infinity;
	for (const r of rects) {
		if (r.id === from) continue;
		const dx = r.x + r.w / 2 - cx;
		const dy = r.y + r.h / 2 - cy;
		const [along, across] =
			direction === 'right'
				? [dx, dy]
				: direction === 'left'
					? [-dx, dy]
					: direction === 'down'
						? [dy, dx]
						: [-dy, dx];
		if (along <= 1e-9) continue;
		const score = along + 2 * Math.abs(across);
		if (score < bestScore) {
			bestScore = score;
			best = r.id;
		}
	}
	return best;
}
