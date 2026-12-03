import { afterEach, describe, expect, it, vi } from 'vitest';
import { afterPaint, whenIdle } from './idle.ts';

describe('whenIdle', () => {
	afterEach(() => {
		vi.useRealTimers();
		delete (window as { requestIdleCallback?: unknown }).requestIdleCallback;
		delete (window as { cancelIdleCallback?: unknown }).cancelIdleCallback;
	});

	it('runs the task when the browser says it is idle, not before, with the timeout given', () => {
		let run: () => void = () => {};
		const request = vi.fn((cb: () => void) => {
			run = cb;
			return 7;
		});
		window.requestIdleCallback = request as never;
		window.cancelIdleCallback = vi.fn();
		const task = vi.fn();
		whenIdle(task, 300);
		expect(task).not.toHaveBeenCalled();
		expect(request).toHaveBeenCalledWith(expect.any(Function), { timeout: 300 });
		run();
		expect(task).toHaveBeenCalledTimes(1);
	});

	it('cancels the idle callback', () => {
		const cancel = vi.fn();
		window.requestIdleCallback = (() => 7) as never;
		window.cancelIdleCallback = cancel;
		whenIdle(() => {})();
		expect(cancel).toHaveBeenCalledWith(7);
	});

	it('falls back to a timer where there is no idle callback (Safari), and the timer can be cancelled', () => {
		vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
		const task = vi.fn();
		whenIdle(task, 300, 50);
		vi.advanceTimersByTime(49);
		expect(task).not.toHaveBeenCalled();
		vi.advanceTimersByTime(1);
		expect(task).toHaveBeenCalledTimes(1);
		whenIdle(task, 300, 50)();
		vi.advanceTimersByTime(100);
		expect(task).toHaveBeenCalledTimes(1);
	});
});

describe('afterPaint', () => {
	afterEach(() => {
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});

	it('runs the task in a task after the next frame, not in the frame itself', () => {
		vi.useFakeTimers();
		let frame: FrameRequestCallback = () => {};
		vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
			frame = cb;
			return 3;
		});
		const task = vi.fn();
		afterPaint(task);
		vi.runAllTimers();
		expect(task).not.toHaveBeenCalled();
		frame(0);
		expect(task).not.toHaveBeenCalled();
		vi.runAllTimers();
		expect(task).toHaveBeenCalledTimes(1);
	});

	it('cancels the frame, or the task once the frame came', () => {
		vi.useFakeTimers();
		let frame: FrameRequestCallback = () => {};
		const cancelFrame = vi.fn();
		vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
			frame = cb;
			return 3;
		});
		vi.stubGlobal('cancelAnimationFrame', cancelFrame);
		const task = vi.fn();
		afterPaint(task)();
		expect(cancelFrame).toHaveBeenCalledWith(3);
		const cancel = afterPaint(task);
		frame(0);
		cancel();
		vi.runAllTimers();
		expect(task).not.toHaveBeenCalled();
	});
});
