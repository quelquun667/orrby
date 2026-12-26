import { afterEach, describe, expect, it, vi } from 'vitest';
import { toast } from 'svelte-sonner';
import { files_action_unavailable } from '#lib/paraglide/messages.js';
import { staleVersion } from '#lib/shell/stale.svelte.ts';
import { drag, dropZone } from './drag.svelte.ts';
import type { FileEntry } from './model.ts';

/*
 * A row dropped on a folder while `actions.ts` cannot be fetched: the person is
 * told once (by the drop, from the reason the move returns), and nothing moves.
 */

const moved = vi.hoisted(() => vi.fn());

vi.mock('./actions.ts', () => {
	moved();
	throw new Error('Failed to fetch dynamically imported module');
});

afterEach(() => {
	vi.restoreAllMocks();
	drag.entry = null;
	drag.over = null;
});

describe('a drop on a folder when actions.ts cannot be fetched', () => {
	it('tells the person once, and moves nothing', async () => {
		const error = vi.spyOn(toast, 'error').mockReturnValue(1);
		vi.spyOn(staleVersion, 'report').mockImplementation(() => {});
		const node = document.createElement('div');
		const stop = dropZone(() => ({
			key: 'folder',
			move: { id: 'f', spaceId: 1, path: [], name: 'Folder' },
			upload: null
		}))(node);
		drag.entry = {
			id: 'a',
			spaceId: 1,
			parentId: null,
			name: 'a',
			kind: 'file'
		} as unknown as FileEntry;
		const event = new Event('drop', { cancelable: true, bubbles: true });
		Object.defineProperty(event, 'dataTransfer', { value: { types: [] } });
		node.dispatchEvent(event);
		await vi.waitFor(() => expect(error).toHaveBeenCalled());
		// Let any second message arrive before counting.
		await new Promise((done) => setTimeout(done, 20));
		expect(error).toHaveBeenCalledTimes(1);
		expect(error).toHaveBeenCalledWith(files_action_unavailable());
		// Only the attempt to load it: no move reached.
		expect(moved).toHaveBeenCalledTimes(1);
		if (typeof stop === 'function') stop();
	});
});
