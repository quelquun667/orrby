import { describe, expect, it } from 'vitest';
import { clearOfSaveBar, toastOffsets } from './pending.svelte.ts';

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

/*
 * A panel fixed at the bottom of the window (Activity) must not cover Save
 * either: while the save bar shows, it sits 12 px above the bar, or where it
 * was when that is higher already (above the menu bar of a phone).
 */
describe('clearOfSaveBar', () => {
	it('keeps the panel where it is without a save bar', () => {
		expect(clearOfSaveBar(16, 0)).toBe(16);
		expect(clearOfSaveBar(96, Number.NaN)).toBe(96);
	});

	it('lifts the panel 12 px above the bar', () => {
		expect(clearOfSaveBar(16, 64.4)).toBe(76);
		expect(clearOfSaveBar(96, 150)).toBe(162);
	});

	it('never lowers the panel under where it was', () => {
		expect(clearOfSaveBar(96, 40)).toBe(96);
	});
});
