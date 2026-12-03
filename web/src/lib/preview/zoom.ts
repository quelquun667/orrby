/** The zoom and pan maths of the image reader, pure so it is unit-tested. */

export const MIN_SCALE = 1;
export const MAX_SCALE = 8;
/** One press of the + or - button. */
export const STEP = 1.25;

export interface View {
	scale: number;
	x: number;
	y: number;
}

export const FIT: View = { scale: 1, x: 0, y: 0 };

export function clampScale(scale: number): number {
	return Math.min(MAX_SCALE, Math.max(MIN_SCALE, scale));
}

/**
 * Keeps the picture from leaving the frame: at most half of the extra size
 * on each side. `frame` and `content` are the sizes of the frame and of the
 * picture at scale 1 (fitted), both centred on the frame.
 */
export function clampPan(
	view: View,
	frame: { width: number; height: number },
	content: { width: number; height: number }
): View {
	const limitX = Math.max(0, (content.width * view.scale - frame.width) / 2);
	const limitY = Math.max(0, (content.height * view.scale - frame.height) / 2);
	return {
		scale: view.scale,
		x: Math.min(limitX, Math.max(-limitX, view.x)),
		y: Math.min(limitY, Math.max(-limitY, view.y))
	};
}

/**
 * Zooms by `factor` around a point given relative to the frame's centre, so
 * the spot under the pointer stays under it.
 */
export function zoomAt(view: View, factor: number, point: { x: number; y: number }): View {
	const scale = clampScale(view.scale * factor);
	if (scale === MIN_SCALE) return FIT;
	const ratio = scale / view.scale;
	return {
		scale,
		x: point.x - (point.x - view.x) * ratio,
		y: point.y - (point.y - view.y) * ratio
	};
}

/** The factor of a pinch: how much the two fingers moved apart. */
export function pinchFactor(
	before: { x: number; y: number }[],
	after: { x: number; y: number }[]
): number {
	const gap = (points: { x: number; y: number }[]) =>
		Math.hypot(points[0].x - points[1].x, points[0].y - points[1].y);
	const was = gap(before);
	return was === 0 ? 1 : gap(after) / was;
}

/** The factor of a wheel event: smooth on a trackpad, about one step per notch of a mouse. */
export function wheelFactor(deltaY: number): number {
	return Math.exp(-deltaY * 0.0022);
}

/**
 * What a horizontal swipe does at scale 1: a long enough, mostly horizontal
 * move goes to the neighbour (a swipe to the left shows the next file).
 */
export function swipeDirection(dx: number, dy: number, minimum = 60): 'next' | 'previous' | null {
	if (Math.abs(dx) < minimum || Math.abs(dx) < Math.abs(dy) * 1.5) return null;
	return dx < 0 ? 'next' : 'previous';
}
