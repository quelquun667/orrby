/**
 * Pointer capture that never throws. `setPointerCapture` and `releasePointerCapture`
 * raise a NotFoundError when the pointer is no longer active (released or cancelled
 * between the event and the call), in real browsers as well as in jsdom 31.3+. The
 * gesture must go on without the capture, so the error is swallowed here only.
 */
export function capturePointer(el: Element | null | undefined, pointerId: number): void {
	try {
		el?.setPointerCapture?.(pointerId);
	} catch {
		// The pointer is gone: carry on without capture.
	}
}

export function releasePointer(el: Element | null | undefined, pointerId: number): void {
	try {
		el?.releasePointerCapture?.(pointerId);
	} catch {
		// Already released: nothing to do.
	}
}
