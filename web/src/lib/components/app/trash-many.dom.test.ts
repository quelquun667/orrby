import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { toast } from 'svelte-sonner';
import { Toaster } from '#lib/components/ui/sonner/index.ts';
import { trashMany } from '#lib/files/actions.ts';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import * as m from '#lib/paraglide/messages.js';

/*
 * Trashing several rows when some are refused: the grouped toast counts and
 * undoes only those that went to the trash, and none appears when all of
 * them were refused.
 */

function entry(id: string): FileEntry {
	return {
		id,
		spaceId: 1,
		parentId: null,
		mime: 'text/plain',
		thumbnail: 'none',
		kind: 'doc',
		name: `${id}.txt`,
		bytes: 1,
		format: 'TXT',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	};
}

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	toast.dismiss();
	files.setEntries([]);
	vi.restoreAllMocks();
});

async function settle() {
	await new Promise((resolve) => setTimeout(resolve, 50));
	flushSync();
}

const liveToasts = () =>
	[...document.querySelectorAll('[data-sonner-toast]')].filter(
		(node) => node.getAttribute('data-removed') !== 'true'
	);

/** The Undo of a toast still on screen (the toasts of a test before linger while they leave). */
const undoButton = () =>
	liveToasts()
		.flatMap((node) => [...node.querySelectorAll('button')])
		.find((b) => b.textContent?.trim() === m.action_undo());

describe('trashing several rows, some refused', () => {
	it('counts and undoes only the rows that went to the trash', async () => {
		const undone: string[] = [];
		vi.spyOn(explorer, 'trash').mockImplementation(async (id: string) => {
			if (id === 'b') throw new Error('refused');
			return async () => void undone.push(id);
		});
		files.setEntries(['a', 'b', 'c'].map(entry));
		mounted.push(mount(Toaster, { target: document.body }));
		await trashMany(['a', 'b', 'c']);
		await settle();
		expect(document.body.textContent).toContain(m.toast_trashed_many({ count: 2 }));
		expect(document.body.textContent).toContain(m.err_generic());
		undoButton()!.click();
		await Promise.resolve();
		expect(undone.sort()).toEqual(['a', 'c']);
	});

	it('shows no grouped toast and no Undo when every row was refused', async () => {
		vi.spyOn(explorer, 'trash').mockRejectedValue(new Error('refused'));
		files.setEntries(['a', 'b'].map(entry));
		mounted.push(mount(Toaster, { target: document.body }));
		await trashMany(['a', 'b']);
		await settle();
		expect(undoButton()).toBeUndefined();
		expect(document.body.textContent).not.toContain(m.toast_trashed_many({ count: 0 }));
		expect(liveToasts().length).toBeGreaterThan(0);
	});
});
