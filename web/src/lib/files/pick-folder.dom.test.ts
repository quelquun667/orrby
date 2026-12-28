import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { toast } from 'svelte-sonner';
import * as m from '#lib/paraglide/messages.js';
import { uploadQueue } from '#lib/upload/index.ts';
import { pickFolderTo } from './actions.ts';
import { explorer } from './explorer.svelte.ts';

/*
 * "Upload a folder": the button opens the browser's folder picker, and what
 * it hands back goes to the upload queue like a dropped folder, with its
 * paths; a folder with nothing in it is said, not ignored.
 */
let input: HTMLInputElement | null;

beforeEach(() => {
	input = null;
	// The picker is an input made on the fly: keep it, and do not open the real one.
	const create = document.createElement.bind(document);
	vi.spyOn(document, 'createElement').mockImplementation(((tag: string) => {
		const element = create(tag);
		if (element instanceof HTMLInputElement) input = element;
		return element;
	}) as typeof document.createElement);
	vi.spyOn(HTMLInputElement.prototype, 'click').mockImplementation(() => {});
});

afterEach(() => {
	vi.restoreAllMocks();
});

function picked(path: string): File {
	const file = new File(['x'], path.split('/').at(-1) ?? path);
	Object.defineProperty(file, 'webkitRelativePath', { value: path });
	return file;
}

/** Fires the picker's `change` with these files. */
function choose(files: File[]) {
	Object.defineProperty(input, 'files', { value: files, configurable: true });
	input!.onchange?.(new Event('change'));
}

describe('pickFolderTo', () => {
	it('opens a picker that chooses a folder, not files', () => {
		pickFolderTo({ spaceId: 7, parentId: null });
		expect(input).not.toBeNull();
		expect(input!.type).toBe('file');
		expect(input!.webkitdirectory).toBe(true);
	});

	it('queues the files with their paths, into the target', async () => {
		vi.spyOn(explorer.api, 'listRoot').mockResolvedValue({ children: [] } as never);
		const enqueue = vi.spyOn(uploadQueue, 'enqueue').mockReturnValue([]);
		pickFolderTo({ spaceId: 7, parentId: null });
		choose([picked('Holidays/a.jpg'), picked('Holidays/2026/b.jpg')]);
		await vi.waitFor(() => expect(enqueue).toHaveBeenCalledTimes(1));
		const [items, target, folders] = enqueue.mock.calls[0];
		expect(items.map((item) => item.relativePath)).toEqual([
			'Holidays/a.jpg',
			'Holidays/2026/b.jpg'
		]);
		expect(target).toEqual({ spaceId: 7, parentId: null });
		expect(folders).toEqual([]);
	});

	it('tells an empty folder instead of doing nothing', async () => {
		const enqueue = vi.spyOn(uploadQueue, 'enqueue').mockReturnValue([]);
		const say = vi.spyOn(toast, 'message').mockImplementation(() => '');
		pickFolderTo({ spaceId: 7, parentId: null });
		choose([]);
		// The choice is read once the file actions are fetched (the gate): wait for the words.
		await vi.waitFor(() => expect(say).toHaveBeenCalledWith(m.upload_folder_empty()));
		// Let the pending tasks run: a function that went on after the words would enqueue now.
		await new Promise((resolve) => setTimeout(resolve, 0));
		expect(enqueue).not.toHaveBeenCalled();
	});
});
