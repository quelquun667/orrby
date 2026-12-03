import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Api, ChildrenResponse, FileNode, Space } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import type { NotesFiles } from './files-port.ts';
import { NotesStore } from './store.svelte.ts';
import { foldersOf } from './view.ts';
import { createMockNotesApi } from './mock.ts';
import Host from './NotesHost.test-host.svelte';
import type { NoteLink, NotesApi } from './types';

/*
 * The link side of the Notes screens (#127), over the in-memory Notes API
 * and a small fake of the files side: a note's links in their four states,
 * linking and unlinking with the folder picker, and the list grouped by
 * linked folder. Alex's "Réunion budget" (4815162342) opens in the editor.
 */
const BUDGET = '4815162342';
const VACANCES = '2718281828';
const READING = '1414213562';

let instance: object | null = null;
let api: NotesApi;
let files: NotesFiles & {
	restore: ReturnType<typeof vi.fn>;
	open: ReturnType<typeof vi.fn>;
	restorable: ReturnType<typeof vi.fn>;
};

function node(id: string, name: string, isDir: boolean, parentId: string | null = null): FileNode {
	return {
		id,
		spaceId: 1,
		parentId,
		name,
		isDir,
		size: 0,
		mime: '',
		thumbnail: 'none',
		createdAt: '2026-11-01T09:00:00.000Z',
		modifiedAt: '2026-11-01T09:00:00.000Z'
	};
}

const space = (id: number, kind: Space['kind'], name: string): Space => ({
	id,
	kind,
	name,
	readOnly: false,
	access: 'full',
	usedBytes: 0,
	quotaBytes: null,
	history: false
});
const SPACE = space(1, 'personal', 'Alex');
const TEAM = space(2, 'shared', 'Équipe');
const PROJETS = node('f-projets', 'Projets', true);

function listing(folder: FileNode | null, children: FileNode[], space = SPACE): ChildrenResponse {
	return {
		space,
		folder,
		path: folder ? [{ id: folder.id, name: folder.name }] : [],
		access: 'full',
		children
	};
}

function fakeApi(): Api {
	return {
		listSpaces: vi.fn(async () => ({ spaces: [SPACE, TEAM] })),
		listRoot: vi.fn(async (spaceId: number) =>
			spaceId === 2
				? listing(null, [node('f-equipe', 'Réunions', true)], TEAM)
				: listing(null, [PROJETS, node('f-plan', 'plan.txt', false)])
		),
		listFolder: vi.fn(async (id: string) =>
			id === 'f-projets'
				? listing(PROJETS, [node('f-devis', 'devis.pdf', false, 'f-projets')])
				: listing(null, [])
		)
	} as unknown as Api;
}

const link = (linkId: number, extra: Partial<NoteLink>): NoteLink => ({
	linkId,
	state: 'live',
	nodeId: `n${linkId}`,
	name: `Item ${linkId}`,
	path: `/Item ${linkId}`,
	isDir: false,
	...extra
});

async function tick(ms = 0) {
	await vi.advanceTimersByTimeAsync(ms);
	flushSync();
	await vi.advanceTimersByTimeAsync(0);
}

async function open(initial = '') {
	instance = mount(Host, { target: document.body, props: { api, files, initial } });
	await tick(10);
}

beforeEach(() => {
	vi.useFakeTimers();
	api = createMockNotesApi();
	files = {
		api: fakeApi(),
		restorable: vi.fn(async () => new Set<string>()),
		restore: vi.fn(async () => {}),
		open: vi.fn(async () => {})
	};
});
afterEach(async () => {
	if (instance) await unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.useRealTimers();
	vi.restoreAllMocks();
});

const section = () => document.querySelector<HTMLElement>('[data-slot="note-links"]')!;
const row = (id: number) => section().querySelector<HTMLElement>(`[data-link="${id}"]`)!;
const rowButton = (scope: ParentNode, label: string) =>
	[...scope.querySelectorAll<HTMLButtonElement>('button')].find(
		(b) => b.getAttribute('aria-label') === label || b.textContent?.trim() === label
	)!;
const dialogButton = (label: string) =>
	[...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(
		(b) => b.getAttribute('aria-label') === label || b.textContent?.trim() === label
	);
async function press(el: HTMLElement | undefined) {
	expect(el).toBeDefined();
	el!.click();
	await tick(10);
}

describe('the links of an open note', () => {
	it('shows the four states: live opens the item, trashed, deleted and unavailable', async () => {
		vi.spyOn(api, 'noteLinks').mockResolvedValue({
			links: [
				link(1, { name: 'Devis', path: '/Travail/Devis' }),
				link(2, { state: 'trashed', name: 'Vieux', path: '/Archives/Vieux' }),
				link(3, { state: 'gone', nodeId: null, name: null, path: null, isDir: null }),
				link(4, { state: 'unavailable', nodeId: null, name: null, path: null, isDir: null })
			]
		});
		await open(BUDGET);

		expect(row(1).dataset.state).toBe('live');
		expect(row(1).textContent).toContain('Devis');
		expect(row(1).textContent).toContain('/Travail/Devis');
		expect(row(2).textContent).toContain(m.notes_link_state_trashed());
		expect(row(2).textContent).toContain('Vieux');
		expect(row(3).textContent).toContain(m.notes_link_state_gone());
		expect(row(4).textContent).toContain(m.notes_link_state_unavailable());
		// A deleted or unavailable item shows no name and no path, only its state.
		expect(row(3).textContent).not.toContain('Item');
		expect(row(4).textContent).not.toContain('Item');

		await press(rowButton(row(1), m.notes_link_open({ name: 'Devis' })));
		expect(files.open).toHaveBeenCalledTimes(1);
		expect(files.open.mock.calls[0][0]).toMatchObject({ linkId: 1, nodeId: 'n1' });
		// Only a live link opens: the others have no open button.
		expect(
			row(2).querySelector('button[aria-label^="' + m.notes_link_open({ name: '' }) + '"]')
		).toBeNull();
	});

	it('offers "Restore" only on a trashed link the caller may restore', async () => {
		files.restorable.mockResolvedValue(new Set(['n2']));
		vi.spyOn(api, 'noteLinks').mockResolvedValue({
			links: [
				link(1, { name: 'Devis' }),
				link(2, { state: 'trashed', name: 'Vieux' }),
				link(3, { state: 'trashed', name: 'Dans un dossier supprimé' }),
				link(4, { state: 'gone', nodeId: null, name: null, path: null, isDir: null })
			]
		});
		await open(BUDGET);

		const restores = [...section().querySelectorAll('button')].filter((b) =>
			b.getAttribute('aria-label')?.startsWith(m.notes_link_restore({ name: '' }))
		);
		expect(restores.map((b) => b.getAttribute('aria-label'))).toEqual([
			m.notes_link_restore({ name: 'Vieux' })
		]);
		expect(row(3).textContent).not.toContain(m.action_restore());
	});

	it('offers no "Restore" when the trash cannot be read', async () => {
		files.restorable.mockRejectedValue(new Error('offline'));
		vi.spyOn(api, 'noteLinks').mockResolvedValue({
			links: [link(2, { state: 'trashed', name: 'Vieux' })]
		});
		await open(BUDGET);
		expect(row(2).textContent).toContain(m.notes_link_state_trashed());
		expect(
			row(2).querySelector('button[aria-label^="' + m.notes_link_restore({ name: '' }) + '"]')
		).toBeNull();
	});

	it('does not read the trash when nothing is in it', async () => {
		await open(BUDGET);
		expect(files.restorable).not.toHaveBeenCalled();
	});

	it('restores a trashed link and reads the links again', async () => {
		files.restorable.mockResolvedValue(new Set(['n2']));
		const read = vi.spyOn(api, 'noteLinks').mockResolvedValueOnce({
			links: [link(2, { state: 'trashed', name: 'Vieux' })]
		});
		read.mockResolvedValue({ links: [link(2, { name: 'Vieux' })] });
		await open(BUDGET);
		await press(rowButton(section(), m.notes_link_restore({ name: 'Vieux' })));
		expect(files.restore).toHaveBeenCalledWith('n2');
		expect(read).toHaveBeenCalledTimes(2);
		expect(row(2).dataset.state).toBe('live');
	});

	it('unlinks one link and keeps the others', async () => {
		const unlink = vi.spyOn(api, 'unlinkNote');
		await open(BUDGET);
		// The seed: a live link "Devis 2026.pdf" (1) and a deleted one (2).
		expect(row(1).textContent).toContain('Devis 2026.pdf');
		await press(rowButton(row(1), m.notes_unlink({ name: 'Devis 2026.pdf' })));
		expect(unlink).toHaveBeenCalledWith(BUDGET, 1);
		expect(section().querySelector('[data-link="1"]')).toBeNull();
		expect(row(2).textContent).toContain(m.notes_link_state_gone());
		// A link without name is removed too.
		await press(rowButton(row(2), m.notes_unlink_anonymous()));
		expect(unlink).toHaveBeenCalledWith(BUDGET, 2);
		expect(section().textContent).toContain(m.notes_links_empty());
	});

	it('keeps the link and says so when unlinking fails', async () => {
		vi.spyOn(api, 'unlinkNote').mockRejectedValue(new Error('boom'));
		await open(BUDGET);
		await press(rowButton(row(1), m.notes_unlink({ name: 'Devis 2026.pdf' })));
		expect(row(1)).not.toBeNull();
	});
});

describe('linking from the editor', () => {
	async function openPicker() {
		await open(BUDGET);
		await press(rowButton(section(), m.notes_links_add()));
		await tick(10);
	}

	it('links a file chosen in the picker', async () => {
		const linked = vi.spyOn(api, 'linkNote');
		await openPicker();
		expect(document.querySelector('[role="dialog"]')?.textContent).toContain('Projets');
		expect(dialogButton(m.notes_link_picker_folder())!.disabled).toBe(true);
		await press(dialogButton(m.notes_link_picker_choose({ name: 'plan.txt' })));
		await press(dialogButton(m.notes_link_picker_file({ name: 'plan.txt' })));
		expect(linked).toHaveBeenCalledWith(BUDGET, 'f-plan');
		expect(document.querySelector('[role="dialog"]')).toBeNull();
		expect(row(3)).not.toBeNull();
	});

	it('links the folder on show after opening it', async () => {
		const linked = vi.spyOn(api, 'linkNote');
		await openPicker();
		await press(dialogButton(m.dialog_picker_open({ name: 'Projets' })));
		expect(document.querySelector('[role="dialog"]')?.textContent).toContain('devis.pdf');
		await press(dialogButton(m.notes_link_picker_folder()));
		expect(linked).toHaveBeenCalledWith(BUDGET, 'f-projets');
	});

	it('lists another space when the person has several', async () => {
		await openPicker();
		const select = document.querySelector<HTMLSelectElement>('[role="dialog"] select')!;
		select.value = '2';
		select.dispatchEvent(new Event('change', { bubbles: true }));
		await tick(10);
		expect(document.querySelector('[role="dialog"]')?.textContent).toContain('Réunions');
	});

	it('says the note has too many links and stays open', async () => {
		const { ApiError } = await import('#lib/api/client.ts');
		vi.spyOn(api, 'linkNote').mockRejectedValue(
			new ApiError(409, 'notes_too_many_links', 'too many')
		);
		await openPicker();
		await press(dialogButton(m.notes_link_picker_choose({ name: 'plan.txt' })));
		await press(dialogButton(m.notes_link_picker_file({ name: 'plan.txt' })));
		expect(document.querySelector('[role="dialog"]')).not.toBeNull();
	});
});

describe('grouping by linked folder', () => {
	const groupBy = () =>
		document.querySelector<HTMLSelectElement>(`[aria-label="${m.notes_group_label()}"]`)!;
	const noteIds = (key: string) =>
		[...document.querySelectorAll<HTMLElement>(`[data-group="${key}"] [data-note]`)].map(
			(r) => r.dataset.note
		);

	async function group() {
		groupBy().value = 'folder';
		groupBy().dispatchEvent(new Event('change', { bubbles: true }));
		await tick(10);
	}

	beforeEach(() => {
		// The list carries the linked folders (the server's `linkedFolders`).
		const real = api.listNotes.bind(api);
		const linksOf = (id: string) =>
			id === BUDGET
				? [
						link(1, {
							nodeId: 'f-b',
							name: 'Budget',
							path: '/Travail/Budget',
							isDir: true
						}),
						link(2, { nodeId: 'f-doc', name: 'doc.pdf', isDir: false })
					]
				: id === VACANCES
					? [
							link(6, { nodeId: 'f-file', name: 'plan.txt', isDir: false }),
							link(3, {
								nodeId: 'f-b',
								name: 'Budget',
								path: '/Travail/Budget',
								isDir: true
							}),
							link(4, {
								nodeId: 'f-a',
								name: 'Archives',
								path: '/Archives',
								isDir: true,
								state: 'trashed'
							})
						]
					: id === READING
						? [
								link(5, {
									state: 'gone',
									nodeId: null,
									name: null,
									path: null,
									isDir: null
								})
							]
						: [];
		vi.spyOn(api, 'listNotes').mockImplementation(async (q) => {
			const list = await real(q);
			return {
				...list,
				notes: list.notes.map((n) => ({ ...n, linkedFolders: foldersOf(linksOf(n.id)) }))
			};
		});
	});

	it('makes one group per linked folder, a note under each of its folders', async () => {
		await open();
		await group();
		const keys = [...document.querySelectorAll<HTMLElement>('[data-group]')].map(
			(g) => g.dataset.group
		);
		// The pinned note first, then the folders by name, then the notes linked to none.
		expect(keys).toEqual(['pinned', 'folder:f-a', 'folder:f-b', 'none']);
		expect(noteIds('folder:f-b').sort()).toEqual([VACANCES]);
		expect(noteIds('folder:f-a')).toEqual([VACANCES]);
		expect(noteIds('none').sort()).toEqual(['1414213562', '1732050807']);
		const archives = document.querySelector('[data-group="folder:f-a"]')!;
		expect(archives.textContent).toContain(m.notes_link_state_trashed());
		expect(archives.textContent).toContain('/Archives');
		expect(document.querySelector('[data-group="none"] h2')?.textContent).toContain(
			m.notes_no_linked_folder()
		);
	});

	it('reads no links per note: the list already carries the folders', async () => {
		const read = vi.spyOn(api, 'noteLinks');
		const list = vi.mocked(api.listNotes);
		await open();
		await group();
		expect(read).not.toHaveBeenCalled();
		expect(list).toHaveBeenCalledTimes(1);
	});

	it('shows a linked folder trashed elsewhere when the tab comes back', async () => {
		await open();
		await group();
		expect(document.querySelector('[data-group="folder:f-b"]')?.textContent).not.toContain(
			m.notes_link_state_trashed()
		);
		const real = vi.mocked(api.listNotes).getMockImplementation()!;
		vi.mocked(api.listNotes).mockImplementation(async (q) => {
			const list = await real(q);
			return {
				...list,
				notes: list.notes.map((n) => ({
					...n,
					linkedFolders: n.linkedFolders.map((f) => ({ ...f, trashed: true }))
				}))
			};
		});
		document.dispatchEvent(new Event('visibilitychange'));
		await tick(10);
		expect(document.querySelector('[data-group="folder:f-b"]')?.textContent).toContain(
			m.notes_link_state_trashed()
		);
	});

	it('follows what the editor links or reads, without asking the server again', async () => {
		const store = new NotesStore(api);
		await store.load();
		store.setGroupBy('folder');
		expect(store.groups.some((g) => g.key === 'folder:f-new')).toBe(false);
		store.setLinks(VACANCES, [
			link(7, { nodeId: 'f-new', name: 'Nouveau', path: '/Nouveau', isDir: true }),
			link(8, { nodeId: 'f-doc', name: 'doc.pdf', isDir: false })
		]);
		const group = store.groups.find((g) => g.key === 'folder:f-new');
		expect(group?.notes.map((n) => n.id)).toEqual([VACANCES]);
		store.setLinks(VACANCES, []);
		expect(store.groups.some((g) => g.key === 'folder:f-new')).toBe(false);
	});
});
