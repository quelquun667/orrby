/**
 * Runs `task` once the browser is idle, at the latest `timeout` ms from now
 * (busy or not). Browsers without `requestIdleCallback` (Safari) run it after
 * `fallbackMs`. Returns what cancels it. Used to fetch, after the first
 * paint, the code a person is about to ask for (a dialog, the viewer, the
 * palette), so the first use finds it already there.
 */
export function whenIdle(task: () => void, timeout = 500, fallbackMs = 0): () => void {
	if (typeof window.requestIdleCallback === 'function') {
		const handle = window.requestIdleCallback(task, { timeout });
		return () => window.cancelIdleCallback(handle);
	}
	const handle = window.setTimeout(task, fallbackMs);
	return () => window.clearTimeout(handle);
}

/**
 * Runs `task` once the next frame is painted (a frame, then a task after it).
 * Used to draw first what is on screen, and the rest right after. Returns
 * what cancels it.
 */
export function afterPaint(task: () => void): () => void {
	let timer: ReturnType<typeof setTimeout> | undefined;
	const frame = requestAnimationFrame(() => {
		timer = setTimeout(task, 0);
	});
	return () => {
		cancelAnimationFrame(frame);
		clearTimeout(timer);
	};
}
