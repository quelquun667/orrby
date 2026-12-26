import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

/*
 * An upload started by a gesture before `UploadWatch` has arrived (its fetch
 * failed and waits for its retry) must still refresh the folder on screen, and
 * once `UploadWatch` is there too, the folder is still refreshed only once.
 */

const sendFiles = vi.fn<(...args: unknown[]) => Promise<void>>();

async function page() {
	vi.resetModules();
	vi.doMock('./actions.ts', async () => ({
		sendFiles,
		holdUploadWatch: (await import('./upload-watch.ts')).holdUploadWatch
	}));
	const { uploadQueue } = await import('#lib/upload/index.ts');
	const { explorer } = await import('./explorer.svelte.ts');
	const listeners = new Set<(target: unknown) => void>();
	const onChanged = vi.spyOn(uploadQueue, 'onChanged').mockImplementation((listener) => {
		listeners.add(listener as never);
		return () => void listeners.delete(listener as never);
	});
	vi.spyOn(explorer, 'isShowing').mockReturnValue(true);
	const reload = vi.spyOn(explorer, 'reload').mockResolvedValue(undefined);
	const { spaces } = await import('./spaces.svelte.ts');
	const refresh = vi.spyOn(spaces, 'refresh').mockResolvedValue(undefined as never);
	return {
		gate: await import('./actions-gate.ts'),
		watch: await import('./upload-watch.ts'),
		listeners,
		onChanged,
		reload,
		refresh
	};
}

beforeEach(() => {
	vi.useFakeTimers();
	sendFiles.mockReset();
});

afterEach(() => {
	vi.useRealTimers();
	vi.doUnmock('./actions.ts');
	vi.restoreAllMocks();
});

describe('an upload started by a gesture', () => {
	it('refreshes the folder on screen before UploadWatch is mounted', async () => {
		const { gate, listeners, reload, refresh } = await page();
		await gate.sendFiles([{ file: new File(['x'], 'x.txt'), relativePath: 'x.txt' }]);
		expect(listeners.size).toBe(1);
		for (const listener of listeners) listener({ spaceId: 1, parentId: null });
		await vi.advanceTimersByTimeAsync(300);
		expect(reload).toHaveBeenCalledTimes(1);
		expect(refresh).toHaveBeenCalledTimes(1);
	});

	it('refreshes only once when UploadWatch is mounted too, and again after a new mount', async () => {
		const { gate, watch, listeners, onChanged, reload } = await page();
		await gate.sendFiles([{ file: new File(['x'], 'x.txt'), relativePath: 'x.txt' }]);
		const release = watch.holdUploadWatch();
		expect(onChanged).toHaveBeenCalledTimes(1);
		expect(listeners.size).toBe(1);
		for (const listener of listeners) listener({ spaceId: 1, parentId: null });
		await vi.advanceTimersByTimeAsync(300);
		expect(reload).toHaveBeenCalledTimes(1);
		// The layout goes away and comes back (a new mount): still there, still once.
		release();
		const again = watch.holdUploadWatch();
		expect(listeners.size).toBe(1);
		for (const listener of listeners) listener({ spaceId: 1, parentId: null });
		await vi.advanceTimersByTimeAsync(300);
		expect(reload).toHaveBeenCalledTimes(2);
		again();
	});
});
