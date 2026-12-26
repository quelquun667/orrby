import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { toast } from 'svelte-sonner';
import type { UploadTarget } from '#lib/upload/contract.ts';
import { holdUploadWatch } from './upload-watch.ts';

/*
 * What the uploads bring to the screen is plugged by the first holder, the
 * gesture that fetched `actions.ts` or `UploadWatch`, and never twice.
 */

const target: UploadTarget = { spaceId: 1, parentId: null };

function fakeQueue() {
	const changed = new Set<(t: UploadTarget) => void>();
	const failed = new Set<(f: never) => void>();
	return {
		changed,
		failed,
		onChanged(listener: (t: UploadTarget) => void) {
			changed.add(listener);
			return () => void changed.delete(listener);
		},
		onFolderFailed(listener: (f: never) => void) {
			failed.add(listener);
			return () => void failed.delete(listener);
		},
		arrive() {
			for (const listener of [...changed]) listener(target);
		},
		dropEmptyFolder() {
			for (const listener of [...failed]) listener({} as never);
		}
	};
}

function fakes() {
	return {
		queue: fakeQueue(),
		shown: { isShowing: vi.fn(() => true), reload: vi.fn(async () => {}) },
		space: { refresh: vi.fn(async () => {}) }
	};
}

beforeEach(() => {
	vi.useFakeTimers();
});

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
});

describe('holdUploadWatch', () => {
	it('shows what arrived in the folder on screen, for a single holder', () => {
		const { queue, shown, space } = fakes();
		holdUploadWatch(queue, shown, space);
		queue.arrive();
		vi.advanceTimersByTime(300);
		expect(shown.reload).toHaveBeenCalledTimes(1);
		expect(space.refresh).toHaveBeenCalledTimes(1);
	});

	it('plugs the listeners once, whoever holds first, and refreshes once', () => {
		const { queue, shown, space } = fakes();
		const error = vi.spyOn(toast, 'error').mockReturnValue(1);
		holdUploadWatch(queue, shown, space);
		holdUploadWatch(queue, shown, space);
		expect(queue.changed.size).toBe(1);
		expect(queue.failed.size).toBe(1);
		queue.arrive();
		queue.dropEmptyFolder();
		vi.advanceTimersByTime(300);
		expect(shown.reload).toHaveBeenCalledTimes(1);
		expect(space.refresh).toHaveBeenCalledTimes(1);
		expect(error).toHaveBeenCalledTimes(1);
	});

	it('keeps the listeners while one holder is left, and drops them after the last', () => {
		const { queue, shown, space } = fakes();
		const first = holdUploadWatch(queue, shown, space);
		const second = holdUploadWatch(queue, shown, space);
		first();
		first();
		expect(queue.changed.size).toBe(1);
		second();
		expect(queue.changed.size).toBe(0);
		expect(queue.failed.size).toBe(0);
	});

	it('plugs them again when the page is mounted again', () => {
		const { queue, shown, space } = fakes();
		for (let round = 0; round < 3; round++) {
			const release = holdUploadWatch(queue, shown, space);
			expect(queue.changed.size).toBe(1);
			queue.arrive();
			vi.advanceTimersByTime(300);
			expect(shown.reload).toHaveBeenCalledTimes(round + 1);
			release();
			expect(queue.changed.size).toBe(0);
		}
	});
});
