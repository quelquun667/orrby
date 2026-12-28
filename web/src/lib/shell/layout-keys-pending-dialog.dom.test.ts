import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import { api } from '#lib/api/index.ts';
import type { Space } from '#lib/api/types.ts';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import { shell } from './shell.svelte.ts';
import LayoutHost from './LayoutHost.test-host.svelte';

const gate = vi.hoisted(() => ({ trashMany: vi.fn(() => Promise.resolve()), pickFiles: vi.fn() }));
vi.mock('#lib/files/actions-gate.ts', async (original) => ({
	...(await original<typeof import('#lib/files/actions-gate.ts')>()),
	...gate
}));

/*
 * The rename, new folder and move dialogs are fetched when the gesture asks for
 * them (#166), so there is a moment between the gesture and the drawn dialog
 * with no modal in the page. The keys typed then belong to the dialog: F2 then
 * Delete must not trash the row, and N then U must not open the file picker.
 */

const row = {
	id: 'a',
	spaceId: 1,
	parentId: null,
	mime: '',
	thumbnail: 'none',
	kind: 'doc',
	name: 'a.txt',
	bytes: 0,
	format: '',
	modifiedAt: new Date(),
	createdAt: new Date()
} as FileEntry;

let instance: object | null = null;

function press(key: string): void {
	document.body.dispatchEvent(
		new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true })
	);
}

beforeEach(() => {
	gate.trashMany.mockClear();
	gate.pickFiles.mockClear();
	vi.spyOn(api, 'listSpaces').mockResolvedValue({ spaces: [] } as never);
	page.route.id = '/(app)/files';
	explorer.space = { id: 1, kind: 'personal', name: 'Alex' } as Space;
	explorer.access = 'full';
	explorer.status = 'ready';
	files.entries = [row];
	files.selectedId = 'a';
	instance = mount(LayoutHost, { target: document.body });
	flushSync();
});

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	shell.dialog = null;
	shell.moving = null;
	files.entries = [];
	files.selectedId = null;
	explorer.space = null;
	explorer.status = 'loading';
	page.route.id = '/(app)';
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the keys between the gesture and the drawn dialog', () => {
	it('work on a page with no dialog asked for (the guard of the test itself)', () => {
		press('Delete');
		expect(gate.trashMany).toHaveBeenCalledTimes(1);
		press('u');
		expect(gate.pickFiles).toHaveBeenCalledTimes(1);
	});

	it('do not trash the row after F2 asked for the rename', () => {
		press('F2');
		expect(shell.dialog).not.toBeNull();
		press('Delete');
		expect(gate.trashMany).not.toHaveBeenCalled();
	});

	it('do not open the file picker after N asked for the new folder', () => {
		press('n');
		expect(shell.dialog).toEqual({ kind: 'create' });
		press('u');
		expect(gate.pickFiles).not.toHaveBeenCalled();
	});

	it('are left to the move dialog while it is asked for', () => {
		shell.moving = { id: 'a' };
		press('Delete');
		press('u');
		expect(gate.trashMany).not.toHaveBeenCalled();
		expect(gate.pickFiles).not.toHaveBeenCalled();
	});
});
