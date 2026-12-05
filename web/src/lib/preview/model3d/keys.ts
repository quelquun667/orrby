/** What a key does on the 3D view, which has the focus. */
export type ModelKeyAction =
	| { kind: 'rotate'; left: number; up: number }
	| { kind: 'pan'; x: number; y: number }
	| { kind: 'zoom'; factor: number }
	| { kind: 'reset' };

/** An arrow turns the model by 15 degrees. */
export const ROTATE_STEP = Math.PI / 12;
/** Shift + an arrow moves it by this many pixels of the view. */
export const PAN_STEP = 40;
/** "+" and "-" zoom by this factor. */
export const ZOOM_STEP = 1.25;

/**
 * The action of a key on the 3D view, or null for a key it leaves alone. The
 * view calls preventDefault on each one it takes, so the viewer's arrows do
 * not change the file while the focus is on the view.
 */
export function modelKeyAction(event: {
	key: string;
	shiftKey: boolean;
	ctrlKey: boolean;
	metaKey: boolean;
	altKey: boolean;
}): ModelKeyAction | null {
	if (event.ctrlKey || event.metaKey || event.altKey) return null;
	const arrows: Record<string, [number, number]> = {
		ArrowLeft: [-1, 0],
		ArrowRight: [1, 0],
		ArrowUp: [0, -1],
		ArrowDown: [0, 1]
	};
	const arrow = arrows[event.key];
	if (arrow) {
		return event.shiftKey
			? { kind: 'pan', x: -arrow[0] * PAN_STEP, y: -arrow[1] * PAN_STEP }
			: { kind: 'rotate', left: arrow[0] * ROTATE_STEP, up: arrow[1] * ROTATE_STEP };
	}
	if (event.key === '+' || event.key === '=') return { kind: 'zoom', factor: ZOOM_STEP };
	if (event.key === '-' || event.key === '_') return { kind: 'zoom', factor: 1 / ZOOM_STEP };
	if (event.key === '0') return { kind: 'reset' };
	return null;
}
