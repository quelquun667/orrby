import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { NodeLinksResponse } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import DetailsBody from '#lib/components/app/DetailsBody.svelte';
import { explorer } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import * as m from '#lib/paraglide/messages.js';
import { notesApi } from './index.ts';

/*
 * "+ Link" > "Link a note" in the details panel of a file (#127), with the
 * real list of front ends: the dialog is loaded when the action is chosen,
 * links an existing note or makes a new one titled like the file, and the
 * "Linked" section reads the links again once it is closed.
 */
vi.mock('./index.ts', async () => {
	const { createMockNotesApi } = await import('./mock.ts');
	return { notesApi: createMockNotesApi() };
});

const BUDGET = '4815162342';
const VACANCES = '2718281828';

let mounted: object[] = [];

const file: FileEntry = {
	id: 'f1',
	spaceId: 1,
	parentId: null,
	mime: 'application/pdf',
	thumbnail: 'none',
	kind: 'pdf',
	name: 'Devis.pdf',
	bytes: 10,
	format: 'PDF',
	modifiedAt: new Date(0),
	createdAt: new Date(0)
};

let reads: ReturnType<typeof vi.spyOn>;

async function settle() {
	await vi.waitFor(() => {
		flushSync();
		expect(document.querySelector('[data-testid="linked-loading"]')).toBeNull();
	});
}

async function openDialog() {
	mounted.push(
		mount(DetailsBody, { target: document.body, props: { entry: file, headingId: 'h' } })
	);
	await settle();
	document
		.querySelector<HTMLElement>(`[aria-label="${m.details_linked_add_label()}"]`)!
		.dispatchEvent(
			new MouseEvent('pointerdown', { bubbles: true, cancelable: true, button: 0 })
		);
	flushSync();
	const item = [...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((i) =>
		i.textContent?.includes(m.notes_linkaction_label())
	);
	expect(item).toBeDefined();
	item!.click();
	await vi.waitFor(() => {
		flushSync();
		expect(document.querySelector('[data-slot="link-note-dialog"]')).not.toBeNull();
		expect(document.querySelector(`[data-note="${BUDGET}"]`)).not.toBeNull();
	});
}

const noteButton = (id: string) =>
	document.querySelector<HTMLButtonElement>(
		`[data-slot="link-note-dialog"] [data-note="${id}"]`
	)!;

beforeEach(() => {
	session.addons = [{ id: 'notes', state: 'added', menu: [] }];
	reads = vi
		.spyOn(explorer.api, 'nodeLinks')
		.mockResolvedValue({ groups: [], unavailable: [] } satisfies NodeLinksResponse);
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	session.addons = [];
	vi.restoreAllMocks();
});

describe('Link a note', () => {
	it('links an existing note to the file and reads the links again', async () => {
		const link = vi.spyOn(notesApi, 'linkNote');
		await openDialog();
		expect(reads).toHaveBeenCalledTimes(1);
		noteButton(VACANCES).click();
		await vi.waitFor(() => expect(link).toHaveBeenCalledWith(VACANCES, 'f1'));
		await vi.waitFor(() => expect(reads).toHaveBeenCalledTimes(2));
		await vi.waitFor(() =>
			expect(document.querySelector('[data-slot="link-note-dialog"]')).toBeNull()
		);
	});

	it('makes a new note titled like the file and links it', async () => {
		const create = vi.spyOn(notesApi, 'createNote');
		const link = vi.spyOn(notesApi, 'linkNote');
		await openDialog();
		const make = [...document.querySelectorAll<HTMLButtonElement>('button')].find((b) =>
			b.textContent?.includes(m.notes_linkdialog_new())
		)!;
		make.click();
		await vi.waitFor(() => expect(create).toHaveBeenCalledWith({ title: 'Devis.pdf' }));
		const made = (await create.mock.results[0].value) as { id: string };
		await vi.waitFor(() => expect(link).toHaveBeenCalledWith(made.id, 'f1'));
		await vi.waitFor(() => expect(reads).toHaveBeenCalledTimes(2));
	});

	it('shows a note already linked to the file as such and does not link it twice', async () => {
		await notesApi.linkNote(BUDGET, 'f1');
		const link = vi.spyOn(notesApi, 'linkNote');
		await openDialog();
		await vi.waitFor(() => expect(noteButton(BUDGET).disabled).toBe(true));
		expect(noteButton(BUDGET).textContent).toContain(m.notes_linkdialog_already());
		noteButton(BUDGET).click();
		expect(link).not.toHaveBeenCalled();
		expect(noteButton('1414213562').disabled).toBe(false);
	});

	it('finds a note by search', async () => {
		vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
		try {
			await openDialog();
			const input = document.querySelector<HTMLInputElement>(
				'[data-slot="link-note-dialog"] input[type="search"]'
			)!;
			input.value = 'vacances';
			input.dispatchEvent(new Event('input', { bubbles: true }));
			await vi.advanceTimersByTimeAsync(300);
			await vi.waitFor(() => {
				flushSync();
				expect(
					[
						...document.querySelectorAll<HTMLElement>(
							'[data-slot="link-note-dialog"] [data-note]'
						)
					].map((b) => b.dataset.note)
				).toEqual([VACANCES]);
			});
		} finally {
			vi.useRealTimers();
		}
	});
});
