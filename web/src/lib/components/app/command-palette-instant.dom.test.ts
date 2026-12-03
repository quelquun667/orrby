import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import type { PlacedNode, SearchResponse, Space } from '#lib/api/types.ts';
import { explorer, files } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import { SEARCH_DEBOUNCE_MS } from '#lib/palette/model.ts';
import { PaletteSearch } from '#lib/palette/search.svelte.ts';
import { connection } from '#lib/shell/online.svelte.ts';
import { shell } from '#lib/shell/shell.svelte.ts';
import CommandPalette from './CommandPalette.svelte';

/*
 * The palette answers at once: what is on screen is found on the keystroke,
 * without the server, and the server's rows are added after, leaving the
 * cursor and the list where they were (issue #174).
 */

function entry(id: string, name: string, kind: FileEntry['kind']): FileEntry {
	return {
		id,
		spaceId: 1,
		parentId: 'dir-1',
		mime: '',
		thumbnail: 'none',
		kind,
		name,
		bytes: 0,
		format: '',
		modifiedAt: new Date(),
		createdAt: new Date()
	};
}

function node(id: string, name: string): PlacedNode {
	return {
		id,
		spaceId: 1,
		parentId: 'dir-1',
		name,
		isDir: false,
		size: 10,
		mime: 'application/pdf',
		thumbnail: 'none',
		createdAt: '2026-11-01T00:00:00Z',
		modifiedAt: '2026-11-01T00:00:00Z',
		spaceName: 'Alex',
		spaceKind: 'personal',
		path: [{ id: 'dir-1', name: 'Reports' }]
	};
}

const ANSWER: SearchResponse = {
	folders: [],
	files: [node('s1', 'report-server.pdf'), node('l1', 'report-local.pdf')],
	addons: [],
	unavailable: [],
	nextCursor: null
};

let resolveSearch: (response: SearchResponse) => void = () => {};
const api = {
	search: vi.fn(
		() =>
			new Promise<SearchResponse>((resolve) => {
				resolveSearch = resolve;
			})
	)
};

let mounted: object[] = [];

beforeEach(() => {
	vi.useFakeTimers();
	api.search.mockClear();
	connection.online = true;
	page.route.id = '/(app)/files/[id]';
	explorer.space = { id: 1, kind: 'personal', name: 'Alex' } as Space;
	explorer.path = [{ id: 'dir-1', name: 'Reports' }];
	explorer.status = 'ready';
	files.entries = [
		entry('l1', 'report-local.pdf', 'pdf'),
		entry('l2', 'reports-archive', 'folder'),
		entry('l3', 'photo.png', 'image')
	];
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	shell.paletteOpen = false;
	files.entries = [];
	explorer.space = null;
	explorer.path = [];
	explorer.status = 'loading';
	page.route.id = '/(app)';
	document.body.innerHTML = '';
	vi.useRealTimers();
});

const field = () => document.querySelector<HTMLInputElement>('input[role="combobox"]')!;
const options = () => [...document.querySelectorAll<HTMLElement>('[role="option"]')];
const names = () => options().map((o) => o.querySelector('span span')?.textContent?.trim());
const selectedName = () =>
	options()
		.find((o) => o.getAttribute('aria-selected') === 'true')
		?.querySelector('span span')
		?.textContent?.trim();

function open(): void {
	shell.paletteOpen = true;
	const search = new PaletteSearch(api, () => connection.online);
	mounted.push(mount(CommandPalette, { target: document.body, props: { search } }));
	flushSync();
}

function type(text: string): void {
	field().value = text;
	field().dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

describe('the palette before the server answers', () => {
	it('lists what is on screen on the first keystroke, with no request and no skeleton', () => {
		open();
		type('r');
		expect(api.search).not.toHaveBeenCalled();
		expect(names()).toContain('report-local.pdf');
		expect(names()).toContain('reports-archive');
		expect(names()).not.toContain('photo.png');
	});

	it('shows them on the second keystroke too, while the server is asked, with no skeleton', async () => {
		open();
		type('re');
		await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
		expect(api.search).toHaveBeenCalledTimes(1);
		expect(names()).toContain('report-local.pdf');
		expect(
			document.querySelector('[aria-hidden="true"] .ui-skeleton, [data-slot="skeleton"]')
		).toBeNull();
	});

	it('adds the server rows after the known ones, without a duplicate, and keeps the cursor row', async () => {
		open();
		type('report');
		await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
		const before = names();
		expect(before.indexOf('report-local.pdf')).toBeGreaterThanOrEqual(0);

		// The cursor goes down to the known file, then the answer arrives.
		field().dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
		flushSync();
		const chosen = selectedName();
		expect(chosen).toBeDefined();
		// The arrow moved the cursor off the first row: otherwise "kept" proves nothing.
		expect(chosen).not.toBe(before[0]);
		resolveSearch(ANSWER);
		await vi.advanceTimersByTimeAsync(0);
		flushSync();

		const after = names();
		expect(after.filter((n) => n === 'report-local.pdf')).toHaveLength(1);
		expect(after).toContain('report-server.pdf');
		// The known rows keep their order and their place at the head of the list.
		expect(after.indexOf('report-local.pdf')).toBeLessThan(after.indexOf('report-server.pdf'));
		expect(selectedName()).toBe(chosen);
	});

	it.each(['error', 'loading'] as const)(
		'offers no place of the folder on screen while it is %s',
		(status) => {
			explorer.status = status;
			open();
			type('r');
			expect(names()).not.toContain('report-local.pdf');
			expect(names()).not.toContain('Reports');
		}
	);

	it('does not offer the provisional row of a new folder', () => {
		files.entries = [...files.entries, entry('provisional-1', 'reports-new', 'folder')];
		open();
		type('r');
		expect(names()).toContain('reports-archive');
		expect(names()).not.toContain('reports-new');
	});
});
