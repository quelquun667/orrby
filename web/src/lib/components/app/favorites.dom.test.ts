import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import type { Space } from '#lib/api/types.ts';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import { spaces } from '#lib/files/spaces.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import FileItem from './FileItem.svelte';
import SelectionBar from './SelectionBar.svelte';
import Sidebar from './SidebarHost.test-host.svelte';

/*
 * Favorites and recent files (#131) on screen: the sidebar leads to both
 * pages, a starred row shows its star, a row of a collection says where it
 * is, and the selection bar stars or unstars the picked rows.
 */
function entry(name: string, starred = false): FileEntry {
	return {
		id: name,
		spaceId: 1,
		parentId: 'docs',
		mime: 'text/plain',
		thumbnail: 'none',
		kind: 'doc',
		name: `${name}.txt`,
		bytes: 1,
		format: 'TXT',
		modifiedAt: new Date(0),
		createdAt: new Date(0),
		...(starred ? { starred } : {})
	};
}

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	files.clearChecked();
	files.setEntries([]);
	explorer.places = {};
	spaces.list = [];
});

function render(component: typeof FileItem | typeof SelectionBar | typeof Sidebar, props = {}) {
	const target = document.createElement('ul');
	document.body.append(target);
	mounted.push(mount(component as typeof Sidebar, { target, props }));
	flushSync();
}

describe('favorites and recent files on screen', () => {
	it('the sidebar links to Recent and Favorites', () => {
		spaces.list = [
			{
				id: 7,
				kind: 'personal',
				name: 'Alex',
				usedBytes: 0,
				quotaBytes: null
			} as unknown as Space
		];
		render(Sidebar);
		const links = [...document.querySelectorAll('a')];
		const recent = links.find((a) => a.textContent?.includes(m.nav_recent()));
		const favorites = links.find((a) => a.textContent?.includes(m.nav_favorites()));
		expect(recent?.getAttribute('href')).toMatch(/\/recent$/);
		expect(favorites?.getAttribute('href')).toMatch(/\/favorites$/);
	});

	it('a starred row shows its star, an unstarred one none', () => {
		render(FileItem, { entry: entry('plan', true), layout: 'rows' });
		render(FileItem, { entry: entry('notes'), layout: 'rows' });
		const stars = document.querySelectorAll(`[aria-label="${m.flag_starred()}"]`);
		expect(stars.length).toBe(1);
		expect(stars[0].closest('[data-entry-id]')?.getAttribute('data-entry-id')).toBe('plan');
	});

	it('a row of a collection says where it is; a row of a folder does not', () => {
		render(FileItem, { entry: entry('notes'), layout: 'rows' });
		expect(document.querySelector('[data-place]')).toBeNull();
		document.body.innerHTML = '';
		explorer.places = {
			plan: { spaceKind: 'shared', spaceName: 'Team', path: [{ id: 'docs', name: 'Docs' }] }
		};
		render(FileItem, { entry: entry('plan'), layout: 'rows' });
		expect(document.querySelector('[data-place]')?.textContent).toBe('Team / Docs');
	});

	it('the selection bar stars the picked rows, or unstars them when all are starred', () => {
		files.setEntries([entry('a', true), entry('b'), entry('c', true)]);
		files.toggleChecked('a');
		files.toggleChecked('b');
		render(SelectionBar);
		const label = () => document.querySelector('[role="region"]')?.textContent ?? '';
		expect(label()).toContain(m.favorites_add());
		files.clearChecked();
		files.select(null);
		files.toggleChecked('a');
		files.toggleChecked('c');
		flushSync();
		expect(label()).toContain(m.favorites_remove());
		expect(label()).not.toContain(m.favorites_add());
	});
});
