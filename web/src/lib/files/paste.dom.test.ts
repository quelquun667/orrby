import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { toast } from 'svelte-sonner';
import type { CopyRequest, Space } from '#lib/api/types.ts';
import { clipboard } from './clipboard.svelte.ts';
import { handlePaste } from './copy.ts';
import { explorer } from './explorer.svelte.ts';
import { spaces } from './spaces.svelte.ts';

const sendFiles = vi.hoisted(() => vi.fn(() => Promise.resolve()));
vi.mock('./actions-gate.ts', async (original) => ({
	...(await original<typeof import('./actions-gate.ts')>()),
	sendFiles
}));

/*
 * Ctrl+V (#98): the files copied on the computer, or a screenshot, go to the
 * upload queue; folders are left out and said so; with no file in the paste,
 * the items Orrby holds are pasted; in a collection there is nowhere to paste.
 */

function pasteEvent(items: unknown[], files: File[] = []): ClipboardEvent {
	const event = new Event('paste', { cancelable: true }) as ClipboardEvent;
	Object.defineProperty(event, 'clipboardData', { value: { items, files } });
	return event;
}

const fileItem = (file: File, directory = false) => ({
	kind: 'file',
	getAsFile: () => file,
	webkitGetAsEntry: () => ({ isDirectory: directory })
});

beforeEach(() => {
	sendFiles.mockClear();
	clipboard.clear();
	vi.spyOn(spaces, 'changed').mockImplementation(() => {});
	explorer.status = 'ready';
	explorer.space = { id: 1, kind: 'personal', name: 'Mes fichiers' } as Space;
	explorer.folder = null;
	explorer.collection = null;
});

afterEach(() => {
	clipboard.clear();
	explorer.status = 'loading';
	explorer.space = null;
	vi.useRealTimers();
	vi.restoreAllMocks();
});

describe('handlePaste', () => {
	it('sends the pasted files to the folder on screen', () => {
		const file = new File(['x'], 'rapport.pdf', { type: 'application/pdf' });
		const event = pasteEvent([fileItem(file)]);
		handlePaste(event);
		expect(event.defaultPrevented).toBe(true);
		expect(sendFiles).toHaveBeenCalledTimes(1);
		const [items, where] = sendFiles.mock.calls[0] as unknown as [
			{ file: File; relativePath: string }[],
			{ spaceId: number; parentId: string | null }
		];
		expect(items.map((i) => i.relativePath)).toEqual(['rapport.pdf']);
		expect(where).toEqual({ spaceId: 1, parentId: null });
	});

	it('renames a screenshot, in local time, with no colon', () => {
		vi.useFakeTimers({ toFake: ['Date'] });
		vi.setSystemTime(new Date(2026, 11, 11, 14, 5, 33));
		const shot = new File(['x'], 'image.png', { type: 'image/png' });
		handlePaste(pasteEvent([fileItem(shot)]));
		const [items] = sendFiles.mock.calls[0] as unknown as [
			{ file: File; relativePath: string }[]
		];
		expect(items[0].relativePath).toMatch(/^(Capture|Screenshot) 2026-12-11 14-05-33\.png$/);
		expect(items[0].file.type).toBe('image/png');
	});

	it('sends nothing for a folder, and says so', () => {
		const message = vi.spyOn(toast, 'message');
		handlePaste(pasteEvent([fileItem(new File([], 'Photos', { type: '' }), true)]));
		expect(sendFiles).not.toHaveBeenCalled();
		expect(message).toHaveBeenCalledTimes(1);
	});

	it('sends the files and says so for the folder among them', () => {
		const message = vi.spyOn(toast, 'message');
		handlePaste(
			pasteEvent([
				fileItem(new File([], 'Photos', { type: '' }), true),
				fileItem(new File(['x'], 'a.txt', { type: 'text/plain' }))
			])
		);
		expect(sendFiles).toHaveBeenCalledTimes(1);
		expect(message).toHaveBeenCalledTimes(1);
	});

	it('pastes what Orrby holds when the paste carries no file', async () => {
		const copyNodes = vi
			.spyOn(explorer.api, 'copyNodes')
			.mockResolvedValue({ nodes: [] } as never);
		clipboard.copy([
			{ id: 'a', name: 'a.txt', kind: 'doc', spaceId: 1, parentId: 'src', bytes: 1 }
		]);
		const event = pasteEvent([{ kind: 'string', getAsFile: () => null }]);
		handlePaste(event);
		await vi.waitFor(() => expect(copyNodes).toHaveBeenCalledTimes(1));
		expect((copyNodes.mock.calls[0][0] as CopyRequest).ids).toEqual(['a']);
		expect(sendFiles).not.toHaveBeenCalled();
		expect(event.defaultPrevented).toBe(true);
	});

	it('the files win over what Orrby holds', () => {
		const copyNodes = vi.spyOn(explorer.api, 'copyNodes');
		clipboard.copy([
			{ id: 'a', name: 'a.txt', kind: 'doc', spaceId: 1, parentId: 'src', bytes: 1 }
		]);
		handlePaste(pasteEvent([fileItem(new File(['x'], 'b.txt', { type: 'text/plain' }))]));
		expect(sendFiles).toHaveBeenCalledTimes(1);
		expect(copyNodes).not.toHaveBeenCalled();
	});

	it('does nothing, and leaves the event to the browser, with nothing to paste', () => {
		const event = pasteEvent([{ kind: 'string', getAsFile: () => null }]);
		handlePaste(event);
		expect(event.defaultPrevented).toBe(false);
		expect(sendFiles).not.toHaveBeenCalled();
	});

	it('asks for an open folder in a collection', () => {
		explorer.collection = 'recent';
		const message = vi.spyOn(toast, 'message');
		const copyNodes = vi.spyOn(explorer.api, 'copyNodes');
		clipboard.copy([
			{ id: 'a', name: 'a.txt', kind: 'doc', spaceId: 1, parentId: 'src', bytes: 1 }
		]);
		handlePaste(pasteEvent([fileItem(new File(['x'], 'b.txt', { type: 'text/plain' }))]));
		handlePaste(pasteEvent([]));
		expect(message).toHaveBeenCalledTimes(2);
		expect(sendFiles).not.toHaveBeenCalled();
		expect(copyNodes).not.toHaveBeenCalled();
	});
});
