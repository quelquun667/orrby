import { describe, expect, it } from 'vitest';
import { SpeedMeter, secondsLeft, splitDuration } from './speed.ts';

describe('SpeedMeter', () => {
	it('is 0 until two samples half a second apart exist', () => {
		const meter = new SpeedMeter();
		expect(meter.speed).toBe(0);
		meter.add(0, 0);
		expect(meter.speed).toBe(0);
		meter.add(200, 1000);
		expect(meter.speed).toBe(0);
	});

	it('measures bytes per second', () => {
		const meter = new SpeedMeter();
		meter.add(0, 0);
		meter.add(1000, 2_000_000);
		expect(meter.speed).toBe(2_000_000);
	});

	it('only looks at the last window', () => {
		const meter = new SpeedMeter(5000);
		meter.add(0, 0);
		meter.add(1000, 10_000_000); // a fast start
		meter.add(10_000, 10_000_000 + 1_000_000);
		meter.add(11_000, 10_000_000 + 2_000_000);
		expect(meter.speed).toBe(1_000_000);
	});

	it('forgets its samples when the upload restarts from further back', () => {
		const meter = new SpeedMeter();
		meter.add(0, 0);
		meter.add(1000, 5000);
		meter.add(2000, 100);
		expect(meter.speed).toBe(0);
		meter.add(3000, 1100);
		expect(meter.speed).toBe(1000);
	});

	it('resets', () => {
		const meter = new SpeedMeter();
		meter.add(0, 0);
		meter.add(1000, 1000);
		meter.reset();
		expect(meter.speed).toBe(0);
	});
});

describe('secondsLeft', () => {
	it('rounds up', () => {
		expect(secondsLeft(1000, 0, 300)).toBe(4);
	});

	it('is unknown at speed 0 and 0 when everything is sent', () => {
		expect(secondsLeft(1000, 100, 0)).toBeNull();
		expect(secondsLeft(1000, 1000, 0)).toBe(0);
	});
});

describe('splitDuration', () => {
	it('shows seconds under a minute', () => {
		expect(splitDuration(45)).toEqual({ hours: 0, minutes: 0, seconds: 45 });
		expect(splitDuration(0)).toEqual({ hours: 0, minutes: 0, seconds: 0 });
	});

	it('rounds up to the minute from a minute on', () => {
		expect(splitDuration(60)).toEqual({ hours: 0, minutes: 1, seconds: 0 });
		expect(splitDuration(61)).toEqual({ hours: 0, minutes: 2, seconds: 0 });
		expect(splitDuration(179)).toEqual({ hours: 0, minutes: 3, seconds: 0 });
	});

	it('splits hours and minutes', () => {
		expect(splitDuration(3600)).toEqual({ hours: 1, minutes: 0, seconds: 0 });
		expect(splitDuration(3900)).toEqual({ hours: 1, minutes: 5, seconds: 0 });
	});
});
