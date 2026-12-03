import { describe, expect, it } from 'vitest';
import { ROTATION_START, dragRotation } from './model.ts';

/*
 * The box starts as the validated mock-up shows it: facing the viewer (no
 * turn), a little from above. Dragging and the turn buttons start from there.
 */
describe('the box start angle', () => {
	it('faces the viewer, from above', () => {
		expect(ROTATION_START.turn).toBe(0);
		expect(ROTATION_START.tilt).toBeGreaterThan(38);
		expect(ROTATION_START.tilt).toBeLessThan(72);
	});

	it('is where reduced motion keeps the box, whatever the drag', () => {
		expect(dragRotation({ turn: 123, tilt: 40 }, 80, 80, true)).toEqual(ROTATION_START);
	});

	it('a drag turns from the start angle, a quarter turn per 180 px', () => {
		expect(dragRotation(ROTATION_START, 180, 0, false).turn).toBe(90);
	});
});
