import { flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { toast } from 'svelte-sonner';
import { Toaster } from '#lib/components/ui/sonner/index.ts';
import { trash, trashMany, UNDO_MS } from '#lib/files/actions.ts';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import * as m from '#lib/paraglide/messages.js';
import { connection } from '#lib/shell/online.svelte.ts';
import type { Space } from '#lib/api/types.ts';
import EmptyState from './EmptyState.svelte';
import ExplorerError from './ExplorerError.svelte';
import FileList from './FileList.svelte';
import OfflineBanner from './OfflineBanner.svelte';

/*
 * The states of the explorer, one test each: loading (a skeleton, never a
 * blank screen), empty (with its action), error (in words, with "Try
 * again"), offline (a band), and the toast that undoes a trashing.
 */

let mounted: object[] = [];
const render = <P extends Record<string, unknown>>(component: Component<P>, props?: P) => {
	const instance = mount(component, { target: document.body, props: props as P });
	mounted.push(instance);
	flushSync();
	return instance;
};

const personal = { id: 1, kind: 'personal', name: 'Alex' } as unknown as Space;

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

beforeEach(() => {
	explorer.space = personal;
	explorer.access = 'write';
	explorer.status = 'ready';
	explorer.failure = 'other';
	files.setEntries([]);
	files.query = '';
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	connection.online = true;
	connection.justBack = false;
	toast.dismiss();
	vi.restoreAllMocks();
	vi.useRealTimers();
});

const text = () => document.body.textContent ?? '';
const buttons = () => [...document.querySelectorAll('button')];

describe('loading', () => {
	it('shows skeleton rows and says it is busy, never a blank page', () => {
		explorer.status = 'loading';
		render(FileList);
		const region = document.querySelector('[role="status"][aria-busy="true"]');
		expect(region).not.toBeNull();
		expect(region!.querySelectorAll('li').length).toBeGreaterThan(3);
		expect(region!.textContent).toContain(m.explorer_loading());
	});
});

describe('empty', () => {
	it('an empty folder says so and offers to send files and to make a folder', () => {
		render(FileList);
		expect(text()).toContain(m.empty_folder_title());
		expect(buttons().map((b) => b.textContent?.trim())).toEqual(
			expect.arrayContaining([m.action_send(), m.action_new_folder()])
		);
	});

	it('a read-only folder explains why there is no action', () => {
		explorer.access = 'read';
		render(FileList);
		expect(text()).toContain(m.empty_folder_hint_readonly());
		expect(buttons()).toHaveLength(0);
	});

	it('a search with no result offers to clear the search', () => {
		files.setEntries([entry('a')]);
		files.query = 'zzz';
		render(EmptyState, { searching: true });
		expect(text()).toContain(m.empty_search_title({ query: 'zzz' }));
		buttons()
			.find((b) => b.textContent?.trim() === m.search_clear())!
			.click();
		expect(files.query).toBe('');
	});
});

describe('error', () => {
	it('says what happened in words and tries again on request', () => {
		explorer.status = 'error';
		explorer.failure = 'other';
		const reload = vi.spyOn(explorer, 'reload').mockResolvedValue();
		render(ExplorerError);
		const alert = document.querySelector('[role="alert"]')!;
		expect(alert.textContent).toContain(m.explorer_error_title());
		expect(alert.textContent).toContain(m.explorer_error_text());
		// Never a technical trace.
		expect(alert.textContent).not.toMatch(
			/Error:|TypeError|stack|at .*\(|https?:\/\/|\b[45]\d\d\b/
		);
		buttons()
			.find((b) => b.textContent?.trim() === m.action_retry())!
			.click();
		expect(reload).toHaveBeenCalledTimes(1);
	});

	it('a missing folder has a way back to My files, not a retry', () => {
		explorer.status = 'error';
		explorer.failure = 'not_found';
		render(ExplorerError);
		expect(text()).toContain(m.explorer_not_found_title());
		expect(text()).toContain(m.action_to_my_files());
		expect(text()).not.toContain(m.action_retry());
	});
});

describe('while the folder is not there', () => {
	it('no "New" and no "Upload" while it loads or when it failed', () => {
		expect(explorer.mayUpload).toBe(true);
		expect(explorer.mayChange).toBe(true);
		for (const status of ['loading', 'error'] as const) {
			explorer.status = status;
			expect(explorer.mayUpload).toBe(false);
			expect(explorer.mayChange).toBe(false);
		}
	});
});

describe('offline', () => {
	it('shows a band while the network is gone, announced politely', () => {
		render(OfflineBanner);
		expect(document.querySelector('[role="status"]')!.getAttribute('aria-live')).toBe('polite');
		expect(text()).not.toContain(m.offline_banner());
		connection.online = false;
		flushSync();
		expect(text()).toContain(m.offline_banner());
	});

	it('says "back online" for a moment when the network returns', () => {
		render(OfflineBanner);
		connection.online = true;
		connection.justBack = true;
		flushSync();
		expect(text()).toContain(m.offline_back());
		expect(text()).not.toContain(m.offline_banner());
	});
});

describe('announcements', () => {
	it('an error toast lands in a polite live region a screen reader reads', async () => {
		render(Toaster);
		toast.error('The upload failed');
		await new Promise((resolve) => setTimeout(resolve, 50));
		flushSync();
		const region = document.querySelector('section[aria-live]');
		expect(region?.getAttribute('aria-live')).toBe('polite');
		expect(region?.textContent).toContain('The upload failed');
	});
});

describe('trash and undo', () => {
	function spyTrash() {
		const undone: string[] = [];
		vi.spyOn(explorer, 'trash').mockImplementation(
			async (id: string) => async () => void undone.push(id)
		);
		return undone;
	}

	it('one file: a toast "moved to trash" with an Undo for 5 seconds, which puts it back', async () => {
		const undone = spyTrash();
		files.setEntries([entry('a')]);
		render(Toaster);
		await trash('a');
		await new Promise((resolve) => setTimeout(resolve, 50));
		flushSync();
		expect(UNDO_MS).toBe(5000);
		const button = [...document.querySelectorAll('[data-sonner-toast] button')].find(
			(b) => b.textContent?.trim() === m.action_undo()
		) as HTMLElement;
		expect(document.body.textContent).toContain(m.toast_trashed());
		expect(button).toBeTruthy();
		button.click();
		await Promise.resolve();
		expect(undone).toEqual(['a']);
	});

	it('several files: one toast with the count and one Undo for all of them', async () => {
		const undone = spyTrash();
		files.setEntries([entry('a'), entry('b'), entry('c')]);
		render(Toaster);
		await trashMany(['a', 'b', 'c']);
		await new Promise((resolve) => setTimeout(resolve, 50));
		flushSync();
		expect(document.body.textContent).toContain(m.toast_trashed_many({ count: 3 }));
		const button = [...document.querySelectorAll('[data-sonner-toast] button')].find(
			(b) => b.textContent?.trim() === m.action_undo()
		) as HTMLElement;
		button.click();
		await Promise.resolve();
		expect(undone.sort()).toEqual(['a', 'b', 'c']);
	});

	it('a refused trashing says why and offers no Undo', async () => {
		vi.spyOn(explorer, 'trash').mockRejectedValue(new Error('boom'));
		files.setEntries([entry('a')]);
		render(Toaster);
		await trash('a');
		await new Promise((resolve) => setTimeout(resolve, 50));
		flushSync();
		const live = [...document.querySelectorAll('[data-sonner-toast]')].filter(
			(node) => node.getAttribute('data-removed') !== 'true'
		);
		expect(live.map((node) => node.textContent)).toEqual([
			expect.stringContaining(m.err_generic())
		]);
		expect(live[0].querySelector('button')).toBeNull();
		expect(live[0].textContent).not.toContain('boom');
	});
});
