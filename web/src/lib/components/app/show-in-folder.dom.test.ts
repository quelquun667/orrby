import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import * as m from '#lib/paraglide/messages.js';
import FileList from './FileList.svelte';

/*
 * "Show in its folder" (#131): from Recent or Favorites a row's menu leads
 * to the folder the file is in, with the file picked (?open=). In a folder
 * the row is already there: no such entry.
 */
vi.mock('$app/paths', () => ({
	// Put the params in the route, to see which folder the address leads to.
	resolve: (route: string, params?: Record<string, string>) =>
		route.replace(/\[(\w+)\]/g, (_, key: string) => params?.[key] ?? ''),
	base: '',
	asset: (p: string) => p
}));

function entry(parentId: string | null): FileEntry {
	return {
		id: 'plan',
		spaceId: 1,
		parentId,
		mime: 'text/plain',
		thumbnail: 'none',
		kind: 'doc',
		name: 'plan.txt',
		bytes: 1,
		format: 'TXT',
		modifiedAt: new Date(0),
		createdAt: new Date(0)
	};
}

let mounted: object[] = [];

beforeEach(() => {
	vi.mocked(goto).mockReset();
	vi.mocked(goto).mockResolvedValue(undefined);
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	explorer.places = {};
	files.setEntries([]);
});

/** Mounts the list of that one row and opens the row's context menu; returns the entries it offers. */
function menuOf(e: FileEntry): HTMLElement[] {
	explorer.status = 'ready';
	files.setEntries([e]);
	const target = document.createElement('div');
	document.body.append(target);
	// The rows share one context menu, which belongs to the list (#174).
	mounted.push(mount(FileList, { target }));
	flushSync();
	const row = document.querySelector('[data-entry-id]') as HTMLElement;
	row.dispatchEvent(
		new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 5, clientY: 5 })
	);
	flushSync();
	return [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')];
}

const label = (items: HTMLElement[], text: string) =>
	items.find((i) => i.textContent?.includes(text));

describe('show in its folder', () => {
	it('a row of a collection offers it, and it leads to the parent folder with ?open=', () => {
		explorer.places = {
			plan: { spaceKind: 'shared', spaceName: 'Team', path: [{ id: 'docs', name: 'Docs' }] }
		};
		const items = menuOf(entry('docs'));
		expect(label(items, m.action_open())).toBeDefined(); // the menu did open
		const show = label(items, m.favorites_show_in_folder());
		expect(show).toBeDefined();
		show?.click();
		expect(goto).toHaveBeenCalledTimes(1);
		expect(goto).toHaveBeenCalledWith('/(app)/files/docs?open=plan');
	});

	it('a file at the root of a space leads to the space with ?open=', () => {
		explorer.places = { plan: { spaceKind: 'shared', spaceName: 'Team', path: [] } };
		const show = label(menuOf(entry(null)), m.favorites_show_in_folder());
		show?.click();
		expect(goto).toHaveBeenCalledTimes(1);
		expect(vi.mocked(goto).mock.calls[0][0]).toBe('/(app)/spaces/1?open=plan');
	});

	it('a row of a folder has no such entry', () => {
		const items = menuOf(entry('docs'));
		expect(label(items, m.action_open())).toBeDefined(); // the menu did open
		expect(label(items, m.favorites_show_in_folder())).toBeUndefined();
	});
});
