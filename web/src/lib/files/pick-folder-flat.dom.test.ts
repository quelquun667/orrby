import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { toast } from 'svelte-sonner';
import * as m from '#lib/paraglide/messages.js';
import { uploadQueue } from '#lib/upload/index.ts';
import { pickFolderTo } from './actions.ts';
import { explorer } from './explorer.svelte.ts';

/*
 * A browser without a folder picker (some phones) opens a file picker for
 * "Upload a folder": the files come back with no folder in their paths. They
 * are still sent, where they were meant to go, and the person is told the
 * folder was not; a real folder says nothing more.
 */
let input: HTMLInputElement | null;

beforeEach(() => {
	input = null;
	const create = document.createElement.bind(document);
	vi.spyOn(document, 'createElement').mockImplementation(((tag: string) => {
		const element = create(tag);
		if (element instanceof HTMLInputElement) input = element;
		return element;
	}) as typeof document.createElement);
	vi.spyOn(HTMLInputElement.prototype, 'click').mockImplementation(() => {});
	vi.spyOn(explorer.api, 'listRoot').mockResolvedValue({ children: [] } as never);
});

afterEach(() => {
	vi.restoreAllMocks();
});

/** A file as the picker hands it: `path` is its webkitRelativePath ('' from a file picker). */
function picked(name: string, path: string): File {
	const file = new File(['x'], name);
	Object.defineProperty(file, 'webkitRelativePath', { value: path });
	return file;
}

function choose(files: File[]) {
	Object.defineProperty(input, 'files', { value: files, configurable: true });
	input!.onchange?.(new Event('change'));
}

describe('pickFolderTo on a browser that picks files instead', () => {
	it('sends the files chosen into the target, and says their folder was not kept', async () => {
		const enqueue = vi.spyOn(uploadQueue, 'enqueue').mockReturnValue([]);
		const say = vi.spyOn(toast, 'message').mockImplementation(() => '');
		pickFolderTo({ spaceId: 7, parentId: null });
		choose([picked('a.jpg', ''), picked('b.jpg', '')]);
		await vi.waitFor(() => expect(enqueue).toHaveBeenCalledTimes(1));
		const [items, target] = enqueue.mock.calls[0];
		expect(items.map((item) => item.relativePath)).toEqual(['a.jpg', 'b.jpg']);
		expect(target).toEqual({ spaceId: 7, parentId: null });
		expect(say).toHaveBeenCalledTimes(1);
		expect(say).toHaveBeenCalledWith(m.upload_folder_flat());
	});

	it('a real folder, even with its files at the top, says nothing more', async () => {
		const enqueue = vi.spyOn(uploadQueue, 'enqueue').mockReturnValue([]);
		const say = vi.spyOn(toast, 'message').mockImplementation(() => '');
		pickFolderTo({ spaceId: 7, parentId: null });
		choose([picked('a.jpg', 'Holidays/a.jpg')]);
		await vi.waitFor(() => expect(enqueue).toHaveBeenCalledTimes(1));
		expect(say).not.toHaveBeenCalled();
	});
});
