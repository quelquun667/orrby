import { describe, expect, it } from 'vitest';
import { toastOffsets } from './pending.svelte.ts';

/*
 * "Press Save" toasts must not cover Save: while the save bar shows, the
 * toasts keep under them the room from the bar's top to the window's bottom,
 * plus a gap of 12 px. Without a bar, sonner's defaults.
 */
describe('toastOffsets', () => {
	it('keeps sonner’s defaults without a save bar', () => {
		expect(toastOffsets(0)).toEqual({ offset: undefined, mobileOffset: undefined });
		expect(toastOffsets(Number.NaN)).toEqual({ offset: undefined, mobileOffset: undefined });
	});

	it('lifts the toasts 12 px above the bar, on desktop and on a phone', () => {
		expect(toastOffsets(97)).toEqual({
			offset: { bottom: 109 },
			mobileOffset: { bottom: 109 }
		});
		expect(toastOffsets(108.4)).toEqual({
			offset: { bottom: 120 },
			mobileOffset: { bottom: 120 }
		});
	});
});
