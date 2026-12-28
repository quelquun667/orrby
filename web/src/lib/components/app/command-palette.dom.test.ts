import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { ApiError } from '#lib/api/client.ts';
import type { AddedAddon, PlacedNode, SearchResponse } from '#lib/api/types.ts';
import { useFrontends, type AddonFrontend } from '#lib/addons/registry.ts';
import { session } from '#lib/auth/session.svelte.ts';
import { pickFiles, pickFilesTo, startCreateFolder } from '#lib/files/actions-gate.ts';
import { spaces } from '#lib/files/spaces.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { paletteCommands } from '#lib/palette/commands.ts';
import { SEARCH_DEBOUNCE_MS } from '#lib/palette/model.ts';
import { PaletteSearch } from '#lib/palette/search.svelte.ts';
import { connection } from '#lib/shell/online.svelte.ts';
import { shell } from '#lib/shell/shell.svelte.ts';
import CommandPalette from './CommandPalette.svelte';
import PaletteHost from './PaletteHost.svelte';

/*
 * The palette as a person uses it: typing, the arrow keys, Enter, Escape. The
 * focus never leaves the field, so every key is sent to it; the rows are
 * reached through aria-activedescendant, as a screen reader does.
 */
vi.mock('#lib/files/actions-gate.ts', async (importOriginal) => ({
	...(await importOriginal<typeof import('#lib/files/actions-gate.ts')>()),
	startCreateFolder: vi.fn(),
	pickFiles: vi.fn(),
	pickFilesTo: vi.fn()
}));

function node(id: string, name: string, isDir: boolean): PlacedNode {
	return {
		id,
		spaceId: 1,
		parentId: isDir ? null : 'dir-1',
		name,
		isDir,
		size: 10,
		mime: isDir ? '' : 'application/pdf',
		thumbnail: 'none',
		createdAt: '2026-11-01T00:00:00Z',
		modifiedAt: '2026-11-01T00:00:00Z',
		spaceName: 'Alex',
		spaceKind: 'personal',
		path: isDir ? [] : [{ id: 'dir-1', name: 'Reports' }]
	};
}

const FULL: SearchResponse = {
	folders: [node('d1', 'Reports 2026', true)],
	files: [node('f1', 'report.pdf', false), node('f2', 'report-old.pdf', false)],
	addons: [
		{
			addon: 'notes',
			items: [{ id: '7', title: 'Report notes', detail: 'Work', path: '/a/notes/7' }]
		}
	],
	unavailable: [],
	nextCursor: null
};

const EMPTY: SearchResponse = {
	folders: [],
	files: [],
	addons: [],
	unavailable: [],
	nextCursor: null
};

const notes: AddedAddon = {
	id: 'notes',
	state: 'added',
	menu: [{ id: 'notes', labelKey: 'k', path: '/a/notes', icon: 'notebook-pen' }]
};
const notesFront: AddonFrontend = {
	id: 'notes',
	screen: async () => ({ default: (() => {}) as never }),
	menuLabels: {},
	searchGroupLabel: () => 'Notes',
	commands: [{ id: 'new-note', label: () => 'New note', keywords: ['write'], run: vi.fn() }]
};

interface Call {
	q: string;
	signal: AbortSignal;
	resolve: (value: SearchResponse) => void;
	reject: (error: unknown) => void;
}
let calls: Call[] = [];
const api = {
	search: vi.fn(
		(q: string, options?: { signal?: AbortSignal }) =>
			new Promise<SearchResponse>((resolve, reject) => {
				calls.push({ q, signal: options!.signal!, resolve, reject });
			})
	)
};

let mounted: object[] = [];
let restoreFrontends: () => void;

function open(search = new PaletteSearch(api, () => connection.online)): PaletteSearch {
	shell.paletteOpen = true;
	mounted.push(mount(CommandPalette, { target: document.body, props: { search } }));
	flushSync();
	return search;
}

beforeEach(() => {
	vi.useFakeTimers();
	calls = [];
	api.search.mockClear();
	vi.mocked(goto).mockClear();
	vi.mocked(startCreateFolder).mockClear();
	vi.mocked(pickFiles).mockClear();
	vi.mocked(pickFilesTo).mockClear();
	session.addons = [notes];
	spaces.list = [{ id: 7, kind: 'personal', name: 'Alex' } as never];
	restoreFrontends = useFrontends([notesFront]);
	connection.online = true;
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	shell.paletteOpen = false;
	shell.helpOpen = false;
	restoreFrontends();
	document.body.innerHTML = '';
	vi.useRealTimers();
	vi.restoreAllMocks();
});

const field = () => document.querySelector<HTMLInputElement>('input[role="combobox"]')!;
const options = () => [...document.querySelectorAll<HTMLElement>('[role="option"]')];
const names = () => options().map((o) => o.querySelector('span span')?.textContent?.trim());
const selected = () => options().find((o) => o.getAttribute('aria-selected') === 'true');

function press(key: string, init: KeyboardEventInit = {}): void {
	field().dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, ...init }));
	flushSync();
}

async function type(text: string, answer: SearchResponse | null = FULL): Promise<void> {
	field().value = text;
	field().dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
	await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS);
	if (answer && calls.length > 0) {
		calls[calls.length - 1].resolve(answer);
		await vi.advanceTimersByTimeAsync(0);
	}
	flushSync();
}

describe('opening', () => {
	it('puts the focus in the field, with the combobox and listbox roles', () => {
		open();
		expect(document.activeElement).toBe(field());
		expect(field().getAttribute('aria-controls')).toBe('palette-listbox');
		expect(field().getAttribute('aria-autocomplete')).toBe('list');
		expect(document.getElementById('palette-listbox')?.getAttribute('role')).toBe('listbox');
	});

	it('shows only the commands under 2 characters, and asks nothing', async () => {
		open();
		expect(names()).toContain(m.nav_trash());
		expect(names()).toContain('New note');
		expect(document.body.textContent).toContain(m.palette_short());
		await type('r');
		expect(api.search).not.toHaveBeenCalled();
		expect(document.querySelector('[role="group"]')?.textContent).toContain(
			m.palette_group_commands()
		);
	});

	it('is not in the page before it is opened, and is fetched when it is', async () => {
		vi.useRealTimers();
		shell.paletteOpen = false;
		mounted.push(mount(PaletteHost, { target: document.body }));
		flushSync();
		expect(document.querySelector('input[role="combobox"]')).toBeNull();
		shell.paletteOpen = true;
		await vi.waitFor(() =>
			expect(document.querySelector('input[role="combobox"]')).not.toBeNull()
		);
	});
});

describe('the keyboard alone', () => {
	it('walks the rows with the arrows and updates aria-activedescendant each time', async () => {
		open();
		await type('rep');
		// Folders, Files, Notes, then the commands that match "rep" (none).
		expect(names()).toEqual(['Reports 2026', 'report.pdf', 'report-old.pdf', 'Report notes']);
		const ids = options().map((o) => o.id);
		expect(new Set(ids).size).toBe(4);

		const seen = [field().getAttribute('aria-activedescendant')];
		for (let i = 0; i < 3; i++) {
			press('ArrowDown');
			seen.push(field().getAttribute('aria-activedescendant'));
		}
		expect(seen).toEqual(ids);
		expect(selected()?.id).toBe(ids[3]);

		press('ArrowDown');
		expect(field().getAttribute('aria-activedescendant')).toBe(ids[0]);
		press('ArrowUp');
		expect(field().getAttribute('aria-activedescendant')).toBe(ids[3]);
		expect(options().filter((o) => o.getAttribute('aria-selected') === 'true')).toHaveLength(1);
		// Nothing but the field ever had the focus.
		expect(document.activeElement).toBe(field());
	});

	it('Enter on a folder opens it', async () => {
		open();
		await type('rep');
		press('Enter');
		expect(goto).toHaveBeenCalledWith('/(app)/files/[id]');
		expect(shell.paletteOpen).toBe(false);
	});

	it('Enter on a file opens its folder with the file to open', async () => {
		open();
		await type('rep');
		press('ArrowDown');
		press('Enter');
		expect(goto).toHaveBeenCalledWith('/(app)/files/[id]?open=f1');
	});

	it('Enter on a component result opens its screen', async () => {
		open();
		await type('rep');
		press('ArrowUp');
		press('Enter');
		expect(goto).toHaveBeenCalledWith('/a/notes/7');
	});

	it('Escape closes the palette and forgets the query', async () => {
		const search = open();
		await type('rep');
		press('Escape');
		expect(shell.paletteOpen).toBe(false);
		expect(search.query).toBe('');
		expect(goto).not.toHaveBeenCalled();
	});

	it('Ctrl+K inside the palette closes it', () => {
		open();
		press('k', { ctrlKey: true });
		expect(shell.paletteOpen).toBe(false);
	});

	it('Enter does nothing while an input method is composing', async () => {
		open();
		await type('rep');
		press('Enter', { isComposing: true });
		expect(goto).not.toHaveBeenCalled();
		expect(shell.paletteOpen).toBe(true);
	});
});

describe('the live search', () => {
	it('cancels the request a newer keystroke replaces', async () => {
		open();
		await type('rep', null);
		expect(calls).toHaveLength(1);
		expect(calls[0].signal.aborted).toBe(false);
		await type('repo', null);
		expect(calls).toHaveLength(2);
		expect(calls[0].signal.aborted).toBe(true);
		expect(calls[1].signal.aborted).toBe(false);
	});

	it('shows the loading state, then the results, with the count announced', async () => {
		open();
		await type('rep', null);
		expect(document.body.textContent).toContain(m.palette_loading());
		expect(document.querySelector('[role="status"]')?.textContent).toContain(
			m.palette_loading()
		);
		calls[0].resolve(FULL);
		await vi.advanceTimersByTimeAsync(0);
		flushSync();
		expect(document.querySelector('[role="status"]')?.textContent).toContain(
			m.results_count({ count: 4 })
		);
	});
});

describe('the groups', () => {
	it('gives each group a heading, in order, with the options inside it', async () => {
		open();
		await type('rep');
		const groups = [...document.querySelectorAll('[role="group"]')];
		expect(groups.map((g) => g.firstElementChild?.textContent?.trim())).toEqual([
			m.palette_group_folders(),
			m.palette_group_files(),
			'Notes'
		]);
		expect(groups.map((g) => g.querySelectorAll('[role="option"]').length)).toEqual([1, 2, 1]);
		for (const group of groups) {
			const label = document.getElementById(group.getAttribute('aria-labelledby')!);
			expect(label).not.toBeNull();
		}
	});

	it('says which component did not answer, without hiding the other groups', async () => {
		open();
		await type('rep', { ...FULL, addons: [], unavailable: ['notes'] });
		expect(names()).toEqual(['Reports 2026', 'report.pdf', 'report-old.pdf']);
		expect(document.body.textContent).toContain(m.palette_unavailable({ names: 'Notes' }));
	});

	it('tells when there are more results than shown', async () => {
		open();
		await type('rep', { ...FULL, nextCursor: 'o:15' });
		expect(document.body.textContent).toContain(m.palette_more());
	});

	it('keeps the commands that match after the results', async () => {
		open();
		await type('trash', { ...FULL, folders: [], files: [], addons: [] });
		expect(names()).toEqual([m.nav_trash()]);
	});
});

describe('the states', () => {
	it('says nothing matches, and still lists the commands that do', async () => {
		open();
		await type('zzz', {
			folders: [],
			files: [],
			addons: [],
			unavailable: [],
			nextCursor: null
		});
		expect(document.body.textContent).toContain(m.palette_empty_title({ query: 'zzz' }));
		expect(document.body.textContent).not.toContain(
			m.palette_empty_files_title({ query: 'zzz' })
		);
		expect(options()).toHaveLength(0);
	});

	it('speaks of files and folders only when a command matches, never of "nothing"', async () => {
		open();
		await type('trash', EMPTY);
		expect(names()).toEqual([m.nav_trash()]);
		expect(document.body.textContent).toContain(
			m.palette_empty_files_title({ query: 'trash' })
		);
		expect(document.body.textContent).not.toContain(m.palette_empty_title({ query: 'trash' }));
	});

	it('shows an error with Retry, which asks again', async () => {
		open();
		await type('rep', null);
		calls[0].reject(new ApiError(500, 'unknown', 'boom'));
		await vi.advanceTimersByTimeAsync(0);
		flushSync();
		expect(document.querySelector('[role="alert"]')?.textContent).toContain(m.palette_error());
		const retry = [...document.querySelectorAll('button')].find(
			(b) => b.textContent?.trim() === m.action_retry()
		)!;
		retry.click();
		expect(calls).toHaveLength(2);
	});

	it('says it is offline, keeps the commands, and searches again when the network is back', async () => {
		connection.online = false;
		open();
		await type('rep', null);
		expect(api.search).not.toHaveBeenCalled();
		expect(document.body.textContent).toContain(m.palette_offline());
		connection.online = true;
		flushSync();
		await vi.advanceTimersByTimeAsync(0);
		expect(api.search).toHaveBeenCalledTimes(1);
	});
});

describe('the commands', () => {
	it('runs a command with Enter, from the keyboard', async () => {
		open();
		await type('corbeille', EMPTY);
		press('Enter');
		expect(goto).toHaveBeenCalledWith('/(app)/trash');
	});

	it('goes to Storage', async () => {
		open();
		await type('stock', EMPTY);
		press('Enter');
		expect(goto).toHaveBeenCalledWith('/(app)/storage');
	});

	it('shows the shortcuts', async () => {
		open();
		await type('raccourcis', EMPTY);
		press('Enter');
		expect(shell.helpOpen).toBe(true);
	});

	it('runs a command of a component', async () => {
		open();
		await type('write', EMPTY);
		press('Enter');
		expect(notesFront.commands![0].run).toHaveBeenCalled();
	});

	it('runs a command with a click, too', async () => {
		open();
		const row = options().find((o) => o.textContent?.includes(m.nav_my_files()))!;
		row.click();
		expect(goto).toHaveBeenCalledWith('/(app)/files');
	});

	it('offers New folder and Upload where the folder on screen allows them', () => {
		const base = {
			onExplorer: true,
			mayChange: true,
			mayUpload: true,
			uploadRoot: null,
			added: []
		};
		const ids = (over: Partial<Parameters<typeof paletteCommands>[0]>) =>
			paletteCommands({ ...base, ...over }).map((c) => c.id);
		expect(ids({})).toEqual(expect.arrayContaining(['new-folder', 'upload', 'go-storage']));
		expect(ids({ mayChange: false, mayUpload: false })).not.toContain('new-folder');
		expect(ids({ mayChange: false, mayUpload: false })).not.toContain('upload');
		// Off the explorer: no folder to create in, Upload goes to "My files".
		expect(ids({ onExplorer: false })).not.toContain('new-folder');
		expect(ids({ onExplorer: false })).not.toContain('upload');
		const root = { spaceId: 7, parentId: null };
		const away = paletteCommands({ ...base, onExplorer: false, uploadRoot: root });
		away.find((c) => c.id === 'upload')!.run();
		expect(pickFilesTo).toHaveBeenCalledWith(root);
		paletteCommands(base)
			.find((c) => c.id === 'upload')!
			.run();
		expect(pickFiles).toHaveBeenCalled();
		paletteCommands(base)
			.find((c) => c.id === 'new-folder')!
			.run();
		expect(startCreateFolder).toHaveBeenCalled();
	});
});

describe('on a phone', () => {
	it('is a full-screen sheet with a close button', () => {
		vi.spyOn(shell, 'isPhone', 'get').mockReturnValue(true);
		open();
		const content = document.querySelector<HTMLElement>('[data-slot="dialog-content"]')!;
		expect(content.className).toContain('h-dvh');
		expect(content.className).toContain('rounded-none');
		expect(content.textContent).toContain(m.action_close());
		expect(document.body.textContent).not.toContain(m.palette_footer_move());
	});

	it('is a centred panel on a desktop, with no close button', () => {
		open();
		const content = document.querySelector<HTMLElement>('[data-slot="dialog-content"]')!;
		expect(content.className).not.toContain('h-dvh');
		expect(content.textContent).not.toContain(m.action_close());
	});
});
