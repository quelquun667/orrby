import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

/*
 * The gestures of the first screen fetch `actions.ts` when one is used. A fetch
 * that fails (network cut, page out of date) must say so and leave everything
 * as it was; one that works must hand the gesture over unchanged.
 */

const actions = {
	trashMany: vi.fn<(ids: readonly string[]) => Promise<void>>(),
	moveTo: vi.fn<(...args: unknown[]) => Promise<string | null>>(),
	sendFiles: vi.fn<(...args: unknown[]) => Promise<void>>(),
	sendPicked: vi.fn<(...args: unknown[]) => Promise<void>>(),
	holdUploadWatch: vi.fn<() => () => void>(() => () => {})
};

/**
 * Loads a fresh gate whose `actions.ts` is the spies above, or fails to load, with
 * the modules it talks to (a reset gives each load its own copies).
 */
async function gate(works: boolean) {
	vi.resetModules();
	if (works) vi.doMock('./actions.ts', () => actions);
	else
		vi.doMock('./actions.ts', () => {
			throw new Error('Failed to fetch dynamically imported module');
		});
	const { toast } = await import('svelte-sonner');
	const { shell } = await import('#lib/shell/shell.svelte.ts');
	const { staleVersion } = await import('#lib/shell/stale.svelte.ts');
	const { files_action_unavailable } = await import('#lib/paraglide/messages.js');
	return {
		...(await import('./actions-gate.ts')),
		toast,
		shell,
		staleVersion,
		unavailable: files_action_unavailable()
	};
}

beforeEach(() => {
	for (const spy of Object.values(actions)) spy.mockReset();
});

afterEach(() => {
	vi.doUnmock('./actions.ts');
	vi.restoreAllMocks();
});

describe('when actions.ts cannot be fetched', () => {
	it('tells the person and does nothing, for a trash', async () => {
		const { trashMany, toast, staleVersion, unavailable } = await gate(false);
		const error = vi.spyOn(toast, 'error').mockReturnValue(1);
		const report = vi.spyOn(staleVersion, 'report');
		await expect(trashMany(['a'])).resolves.toBeUndefined();
		expect(error).toHaveBeenCalledWith(unavailable);
		expect(report).toHaveBeenCalledTimes(1);
		expect(actions.trashMany).not.toHaveBeenCalled();
	});

	it('returns the reason in words for a move, the way a failed move does', async () => {
		const { moveTo, toast, unavailable } = await gate(false);
		const error = vi.spyOn(toast, 'error').mockReturnValue(1);
		await expect(
			moveTo({ id: 'a', name: 'a', kind: 'file' } as never, { id: null, name: 'Home' })
		).resolves.toBe(unavailable);
		// The reason is returned, and the caller shows it: no message from the gate.
		expect(error).not.toHaveBeenCalled();
	});

	it('tells the person for files handed over, and queues nothing', async () => {
		const { sendFiles, toast, unavailable } = await gate(false);
		const error = vi.spyOn(toast, 'error').mockReturnValue(1);
		await sendFiles([{ file: new File(['x'], 'x.txt'), relativePath: 'x.txt' }]);
		expect(error).toHaveBeenCalledWith(unavailable);
		expect(actions.sendFiles).not.toHaveBeenCalled();
	});

	it('opens the picker at once, and tells the person after the choice', async () => {
		const click = vi.spyOn(HTMLInputElement.prototype, 'click').mockImplementation(() => {});
		let input: HTMLInputElement | undefined;
		vi.spyOn(document, 'createElement').mockImplementation(((tag: string) => {
			const element = Document.prototype.createElement.call(document, tag);
			if (tag === 'input') input = element as HTMLInputElement;
			return element;
		}) as never);
		const { pickFiles, toast, unavailable } = await gate(false);
		const error = vi.spyOn(toast, 'error').mockReturnValue(1);
		pickFiles();
		// The picker is opened inside the gesture, before anything is fetched.
		expect(click).toHaveBeenCalledTimes(1);
		input?.onchange?.(new Event('change'));
		await vi.waitFor(() => expect(error).toHaveBeenCalledWith(unavailable));
		expect(actions.sendPicked).not.toHaveBeenCalled();
	});

	it('still opens the dialogs that need no fetch', async () => {
		const { startCreateFolder, shell } = await gate(false);
		startCreateFolder();
		expect(shell.dialog).toEqual({ kind: 'create' });
	});
});

describe('when actions.ts is fetched', () => {
	it('hands a trash over with its ids', async () => {
		const { trashMany } = await gate(true);
		await trashMany(['a', 'b']);
		expect(actions.trashMany).toHaveBeenCalledWith(['a', 'b']);
	});

	it('hands a move over and returns its answer', async () => {
		actions.moveTo.mockResolvedValueOnce('No room.');
		const { moveTo } = await gate(true);
		const entry = { id: 'a', name: 'a', kind: 'file' } as never;
		const target = { id: 'f', name: 'Folder' };
		await expect(moveTo(entry, target)).resolves.toBe('No room.');
		expect(actions.moveTo).toHaveBeenCalledWith(entry, target);
	});

	it('hands files over with their target and folders', async () => {
		const { sendFiles } = await gate(true);
		const items = [{ file: new File(['x'], 'x.txt'), relativePath: 'x.txt' }];
		await sendFiles(items, { spaceId: 1, parentId: null }, ['Holidays']);
		expect(actions.sendFiles).toHaveBeenCalledWith(items, { spaceId: 1, parentId: null }, [
			'Holidays'
		]);
	});

	it('sends what the picker chose, to the target given', async () => {
		vi.spyOn(HTMLInputElement.prototype, 'click').mockImplementation(() => {});
		let input: HTMLInputElement | undefined;
		vi.spyOn(document, 'createElement').mockImplementation(((tag: string) => {
			const element = Document.prototype.createElement.call(document, tag);
			if (tag === 'input') input = element as HTMLInputElement;
			return element;
		}) as never);
		const { pickFilesTo } = await gate(true);
		pickFilesTo({ spaceId: 3, parentId: 'f' });
		expect(input?.multiple).toBe(true);
		input?.onchange?.(new Event('change'));
		await vi.waitFor(() =>
			expect(actions.sendPicked).toHaveBeenCalledWith(input?.files, {
				spaceId: 3,
				parentId: 'f'
			})
		);
	});
});
