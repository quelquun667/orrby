import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import { createMockNotesApi } from './mock.ts';
import Host from './NotesHost.test-host.svelte';
import type { NotesApi } from './types';

/*
 * The Notes screens mounted for real over the in-memory API (Alex's four
 * notes: "Réunion budget" pinned, in Travail, tagged urgent; "Vacances à
 * Étretat" and "Reading list" in Perso; an untitled one, tagged idées).
 * Timers are faked: the autosave waits 800 ms, the search 250 ms.
 */
const BUDGET = '4815162342';
const VACANCES = '2718281828';
const READING = '1414213562';
const IDEE = '1732050807';

let instance: object | null = null;
let api: NotesApi;
let navigated: string[];

async function tick(ms = 0) {
	await vi.advanceTimersByTimeAsync(ms);
	flushSync();
	await vi.advanceTimersByTimeAsync(0);
}

async function open(initial = '') {
	navigated = [];
	instance = mount(Host, {
		target: document.body,
		props: { api, initial, onnavigate: (to: string) => navigated.push(to) }
	});
	await tick(10);
}

beforeEach(() => {
	vi.useFakeTimers();
	api = createMockNotesApi();
});
afterEach(async () => {
	if (instance) await unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.useRealTimers();
	vi.restoreAllMocks();
});

const rows = (scope: ParentNode = document) =>
	[...scope.querySelectorAll<HTMLElement>('[data-note]')].map((row) => row.dataset.note);
const group = (key: string) => document.querySelector<HTMLElement>(`[data-group="${key}"]`);
const row = (id: string) => document.querySelector<HTMLElement>(`[data-note="${id}"]`)!;
const field = (label: string) =>
	document.querySelector<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>(
		`[aria-label="${label}"]`
	)!;
const button = (label: string) =>
	[...document.querySelectorAll<HTMLButtonElement>('button')].find(
		(b) => b.getAttribute('aria-label') === label || b.textContent?.trim() === label
	)!;
const saveState = () =>
	document.querySelector<HTMLElement>('[data-slot="save-state"]')!.textContent?.trim();

async function type(el: HTMLInputElement | HTMLTextAreaElement, value: string) {
	el.value = value;
	el.dispatchEvent(new Event('input', { bubbles: true }));
	await tick();
}
async function choose(el: HTMLSelectElement, value: string) {
	el.value = value;
	el.dispatchEvent(new Event('change', { bubbles: true }));
	await tick(10);
}

describe('the list', () => {
	it('shows the pinned note first, then the latest change first, an untitled note by its first line', async () => {
		await open();
		expect(rows()).toEqual([BUDGET, IDEE, READING, VACANCES]);
		expect(rows(group('pinned')!)).toEqual([BUDGET]);
		expect(row(IDEE).textContent).toContain('Idée : ranger les photos par année.');
		expect(row(BUDGET).textContent).toContain('Travail');
		expect(row(BUDGET).textContent).toContain('urgent');
	});

	it('heads the notes under the pinned ones, so the two are told apart', async () => {
		await open();
		const heads = [...document.querySelectorAll('[data-slot="note-list"] h2')].map((h) =>
			h.textContent?.trim()
		);
		expect(heads).toEqual([m.notes_pinned(), m.notes_others()]);
		// Nothing pinned: one list, no heading.
		await unmount(instance!);
		instance = null;
		document.body.innerHTML = '';
		await api.updateNote(BUDGET, { pinned: false });
		await open();
		expect(document.querySelector('[data-slot="note-list"] h2')).toBeNull();
	});

	it('sorts by title when asked, the pinned note staying first', async () => {
		// A change makes "Alpha" the latest: the two orders now differ.
		await api.updateNote(VACANCES, { title: 'Alpha' });
		await open();
		expect(rows()).toEqual([BUDGET, VACANCES, IDEE, READING]);
		await choose(field(m.notes_sort_label()) as HTMLSelectElement, 'title');
		expect(rows()).toEqual([BUDGET, IDEE, VACANCES, READING]);
	});

	it('groups by notebook, then by tag, with the notes without one last', async () => {
		await open();
		await choose(field(m.notes_group_label()) as HTMLSelectElement, 'notebook');
		// Travail holds only the pinned note, which has its own section.
		expect(group('notebook:1')).toBeNull();
		expect(rows(group('notebook:2')!)).toEqual([READING, VACANCES]);
		expect(group('notebook:2')!.querySelector('h2')!.textContent).toContain('Perso');
		expect(rows(group('none')!)).toEqual([IDEE]);
		expect(group('none')!.querySelector('h2')!.textContent).toContain(m.notes_no_notebook());

		await choose(field(m.notes_group_label()) as HTMLSelectElement, 'tag');
		expect(rows(group('tag:2')!)).toEqual([IDEE, VACANCES]);
		expect(rows(group('none')!)).toEqual([READING]);
		expect(group('none')!.querySelector('h2')!.textContent).toContain(m.notes_no_tag());
	});

	it('limits the list to a notebook or a tag', async () => {
		await open();
		await choose(field(m.notes_filter_label()) as HTMLSelectElement, 'nb:2');
		expect(rows()).toEqual([READING, VACANCES]);
		await choose(field(m.notes_filter_label()) as HTMLSelectElement, 'tag:2');
		expect(rows()).toEqual([IDEE, VACANCES]);
	});

	it('searches the title and the text, accents ignored, and brings the list back', async () => {
		await open();
		await type(field(m.notes_search_label()) as HTMLInputElement, 'etretat');
		expect(document.querySelector('[data-slot="search-results"]')).toBeNull();
		await tick(300);
		const hits = document.querySelector('[data-slot="search-results"]')!;
		expect(hits.querySelectorAll('li')).toHaveLength(1);
		expect(hits.textContent).toContain('Vacances à Étretat');

		await type(field(m.notes_search_label()) as HTMLInputElement, 'zzzz');
		await tick(300);
		expect(document.body.textContent).toContain(m.notes_search_none({ query: 'zzzz' }));

		await type(field(m.notes_search_label()) as HTMLInputElement, '');
		expect(rows()).toEqual([BUDGET, IDEE, READING, VACANCES]);
	});

	it('opens a note through the address and shows it beside the list', async () => {
		await open();
		row(VACANCES).click();
		await tick(10);
		expect(navigated).toEqual([VACANCES]);
		expect((field(m.notes_title_label()) as HTMLInputElement).value).toBe('Vacances à Étretat');
		expect((field(m.notes_body_label()) as HTMLTextAreaElement).value).toContain('le gîte');
		expect(row(VACANCES).getAttribute('aria-current')).toBe('true');
	});

	it('keeps the list on a phone until a note is open, then the editor with a way back', async () => {
		await open();
		const aside = document.querySelector('aside')!;
		const editor = document.querySelector('[data-slot="notes"] > section')!;
		expect(aside.classList.contains('max-md:hidden')).toBe(false);
		expect(editor.classList.contains('max-md:hidden')).toBe(true);
		row(READING).click();
		await tick(10);
		expect(aside.classList.contains('max-md:hidden')).toBe(true);
		expect(editor.classList.contains('max-md:hidden')).toBe(false);
		button(m.notes_back()).click();
		await tick(10);
		expect(navigated).toEqual([READING, '']);
		expect(aside.classList.contains('max-md:hidden')).toBe(false);
	});

	it('creates a note and opens it', async () => {
		await open();
		button(m.notes_new()).click();
		await tick(10);
		expect(navigated).toHaveLength(1);
		expect(rows()).toContain(navigated[0]);
		expect((field(m.notes_title_label()) as HTMLInputElement).value).toBe('');
	});
});

describe('the editor', () => {
	it('pins a note, and it moves to the pinned section', async () => {
		await open(VACANCES);
		button(m.notes_pin()).click();
		await tick(10);
		expect(rows(group('pinned')!)).toEqual([VACANCES, BUDGET]);
		expect((await api.getNote(VACANCES)).pinned).toBe(true);
		expect(button(m.notes_unpin()).getAttribute('aria-pressed')).toBe('true');
	});

	it('puts a note in a notebook and gives it a tag, created on the way', async () => {
		await open(IDEE);
		await choose(field(m.notes_notebook_label()) as HTMLSelectElement, '1');
		expect((await api.getNote(IDEE)).notebookId).toBe(1);

		await type(field(m.notes_tag_add_label()) as HTMLInputElement, 'À lire');
		field(m.notes_tag_add_label()).closest('form')!.requestSubmit();
		await tick(20);
		const tags = (await api.tags()).tags;
		const made = tags.find((t) => t.name === 'À lire')!;
		expect((await api.getNote(IDEE)).tagIds).toContain(made.id);
		expect(document.querySelector('ul[aria-label]')!.textContent).toContain('À lire');

		button(m.notes_tag_remove({ name: 'À lire' })).click();
		await tick(10);
		expect((await api.getNote(IDEE)).tagIds).not.toContain(made.id);
	});

	it('deletes a note after a confirmation', async () => {
		await open(READING);
		button(m.notes_delete()).click();
		await tick(10);
		const dialog = document.querySelector('[role="dialog"]')!;
		expect(dialog.textContent).toContain('Reading list');
		[...dialog.querySelectorAll('button')]
			.find((b) => b.textContent?.trim() === m.notes_delete_confirm())!
			.click();
		await tick(20);
		await expect(api.getNote(READING)).rejects.toThrow();
		expect(rows()).not.toContain(READING);
		expect(navigated).toEqual(['']);
	});
});

describe('the automatic saving', () => {
	it('saves the text after a pause, shows it, and the list follows', async () => {
		const update = vi.spyOn(api, 'updateNote');
		await open(READING);
		const body = field(m.notes_body_label()) as HTMLTextAreaElement;
		await type(body, 'First');
		await tick(500);
		await type(body, 'First draft of the list');
		expect(saveState()).toBe(m.notes_save_saving());
		await tick(799);
		expect(update).not.toHaveBeenCalled();
		await tick(1);
		expect(update).toHaveBeenCalledOnce();
		expect(update).toHaveBeenCalledWith(READING, { body: 'First draft of the list' });
		expect(saveState()).toBe(m.notes_save_saved());
		expect((await api.getNote(READING)).body).toBe('First draft of the list');
		expect(row(READING).textContent).toContain('First draft of the list');
	});

	it('shows a failure, tries again by itself, and keeps what was typed', async () => {
		const real = api.updateNote.bind(api);
		const update = vi
			.spyOn(api, 'updateNote')
			.mockRejectedValueOnce(new ApiError(0, 'network', 'offline'))
			.mockImplementation(real);
		await open(READING);
		const title = field(m.notes_title_label()) as HTMLInputElement;
		await type(title, 'Books');
		await tick(800);
		expect(saveState()).toBe(m.notes_save_failed_retry());
		expect(title.value).toBe('Books');
		expect(button(m.notes_save_retry_now())).toBeTruthy();
		await tick(3000);
		expect(update).toHaveBeenCalledTimes(2);
		expect(saveState()).toBe(m.notes_save_saved());
		expect((await api.getNote(READING)).title).toBe('Books');
	});

	it('does not try again what the server refused, and "Try now" does', async () => {
		const real = api.updateNote.bind(api);
		const update = vi
			.spyOn(api, 'updateNote')
			.mockRejectedValueOnce(new ApiError(413, 'notes_body_too_large', 'too big'))
			.mockImplementation(real);
		await open(READING);
		await type(field(m.notes_body_label()) as HTMLTextAreaElement, 'x');
		await tick(800);
		expect(saveState()).toBe(m.notes_save_failed());
		await tick(60_000);
		expect(update).toHaveBeenCalledTimes(1);
		button(m.notes_save_retry_now()).click();
		await tick(10);
		expect(update).toHaveBeenCalledTimes(2);
		expect(saveState()).toBe(m.notes_save_saved());
	});

	it('sends what is waiting when another note is opened', async () => {
		const update = vi.spyOn(api, 'updateNote');
		await open(READING);
		await type(field(m.notes_body_label()) as HTMLTextAreaElement, 'Quick note');
		row(VACANCES).click();
		await tick(10);
		expect(update).toHaveBeenCalledWith(READING, { body: 'Quick note' });
	});
});

describe('the rendered view', () => {
	it('leaves a script, an event handler and a javascript: link inert', async () => {
		const hostile = [
			'# Plan',
			'',
			'<script>window.__pwned = 1</script>',
			'',
			'<img src="x" onerror="window.__pwned = 2">',
			'',
			'[click me](javascript:window.__pwned=3)',
			'',
			'**bold** stays'
		].join('\n');
		await api.updateNote(READING, { body: hostile });
		await open(READING);
		button(m.notes_mode_preview()).click();
		await tick(300);
		const view = document.querySelector<HTMLElement>('[data-slot="note-rendered"]')!;
		expect(view.querySelector('h1')!.textContent).toBe('Plan');
		expect(view.querySelector('strong')!.textContent).toBe('bold');
		expect(view.querySelector('script, iframe, object, embed, [onerror]')).toBeNull();
		for (const a of view.querySelectorAll('a')) {
			expect(a.getAttribute('href') ?? '').not.toMatch(/^\s*javascript:/i);
		}
		expect((window as unknown as { __pwned?: number }).__pwned).toBeUndefined();
		expect(document.querySelector('script')).toBeNull();
	});
});

describe('the Export button of the screen', () => {
	afterEach(() => {
		session.canExport = false;
	});

	it('links to the notes export', async () => {
		session.canExport = true;
		await open();
		const link = document.querySelector<HTMLAnchorElement>('a[data-export]');
		expect(link?.getAttribute('href')).toBe('/api/v1/addons/notes/export');
	});
});
