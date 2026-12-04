import { flushSync, mount, unmount, type Component } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { ChildrenResponse, FileNode, Space } from '#lib/api/types.ts';
import { session } from '#lib/auth/session.svelte.ts';
import * as m from '#lib/paraglide/messages.js';
import ExportBlock from './ExportBlock.svelte';
import ImportReportView from './ImportReportView.svelte';
import PickHost from './PickFileDialogHost.test-host.svelte';
import { readReport } from './rules.ts';

/*
 * "My data" in the browser: the protected export (a form into a hidden frame,
 * the exports turned off), the summary of an import, and the keyboard and focus
 * of the dialog that picks an archive in the personal space.
 */
let mounted: object[] = [];
let stopWatching: AbortController | undefined;

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	session.canExport = false;
	vi.restoreAllMocks();
	vi.useRealTimers();
	stopWatching?.abort();
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

function type(id: string, value: string) {
	const input = document.getElementById(id) as HTMLInputElement;
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

function key(target: EventTarget, name: string) {
	target.dispatchEvent(
		new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true })
	);
}

const PHRASE = 'une phrase assez longue';

describe('the export of all my data', () => {
	beforeEach(() => {
		session.canExport = true;
	});

	async function open() {
		mounted.push(mount(ExportBlock, { target: document.body }));
		await settle();
	}

	const protect = async () => {
		(document.querySelector('input[type="checkbox"]') as HTMLInputElement).click();
		await settle();
	};
	const button = () => document.querySelector<HTMLButtonElement>('form button[type="submit"]')!;

	it('downloads the archive with a link, nothing asked', async () => {
		await open();
		const link = document.querySelector<HTMLAnchorElement>('a[data-export="archive"]')!;
		expect(link.getAttribute('href')).toBe('/api/v1/account/export');
		expect(link.hasAttribute('download')).toBe(true);
		expect(document.querySelector('form')).toBeNull();
	});

	it('has no button when the administrator turned the exports off', async () => {
		session.canExport = false;
		await open();
		expect(document.querySelector('[data-export-off]')?.textContent).toBe(
			m.my_data_export_off()
		);
		expect(document.querySelector('a, button')).toBeNull();
	});

	/**
	 * What the form sends: the browser builds the entries once the handlers
	 * of the page are over, so this listener (the document's, after the
	 * form's own) reads them as the browser would. It stops the navigation
	 * jsdom does not have.
	 */
	function watchSubmit() {
		const sent: { entries: [string, string][]; prevented: boolean }[] = [];
		stopWatching = new AbortController();
		document.addEventListener(
			'submit',
			(event) => {
				const form = event.target as HTMLFormElement;
				sent.push({
					entries: [...new FormData(form)].map(([k, v]) => [k, String(v)]),
					prevented: event.defaultPrevented
				});
				event.preventDefault();
			},
			{ signal: stopWatching.signal }
		);
		return sent;
	}
	const form = () => document.querySelector<HTMLFormElement>('form[data-export-form]')!;
	const fill = (phrase: string, again = phrase) => {
		type('my-data-passphrase', phrase);
		type('my-data-passphrase-confirm', again);
	};

	it('waits for 12 characters and the same phrase twice before it sends', async () => {
		const sent = watchSubmit();
		await open();
		await protect();
		expect(button().disabled).toBe(true);
		fill('court');
		expect(button().disabled).toBe(true);
		expect(document.body.textContent).toContain(m.my_data_err_too_short());
		fill(PHRASE, `${PHRASE}!`);
		expect(button().disabled).toBe(true);
		expect(document.body.textContent).toContain(m.my_data_err_mismatch());
		// A submit that gets through anyway (Enter in a field) is held back.
		form().requestSubmit();
		expect(sent).toEqual([{ entries: [['passphrase', PHRASE]], prevented: true }]);
		expect(document.querySelector('[data-export-sent]')).toBeNull();
	});

	it('sends a form into a hidden frame: the phrase alone, the page stays, the fields are cleared', async () => {
		const sent = watchSubmit();
		await open();
		await protect();
		fill(PHRASE);
		expect(button().disabled).toBe(false);
		const frame = document.querySelector('iframe')!;
		expect(form().method).toBe('post');
		expect(form().getAttribute('action')).toBe('/api/v1/account/export');
		expect(frame.name).not.toBe('');
		expect(form().target).toBe(frame.name);
		expect(frame.hidden).toBe(true);
		form().requestSubmit();
		// Only the passphrase goes, under its name; the second field has none.
		expect(sent).toEqual([{ entries: [['passphrase', PHRASE]], prevented: false }]);
		await settle();
		expect((document.getElementById('my-data-passphrase') as HTMLInputElement).value).toBe('');
		expect(
			(document.getElementById('my-data-passphrase-confirm') as HTMLInputElement).value
		).toBe('');
		const note = document.querySelector('[data-export-sent]')!;
		expect(note.getAttribute('data-export-sent')).toBe('started');
		expect(note.getAttribute('role')).toBe('status');
		expect(note.textContent?.trim()).toBe(m.my_data_export_starting());
	});

	it('keeps the button off for ten seconds, then gives it back', async () => {
		watchSubmit();
		await open();
		await protect();
		fill(PHRASE);
		vi.useFakeTimers();
		form().requestSubmit();
		vi.advanceTimersByTime(1);
		fill(PHRASE);
		expect(button().disabled).toBe(true);
		vi.advanceTimersByTime(9_000);
		flushSync();
		expect(button().disabled).toBe(true);
		vi.advanceTimersByTime(1_500);
		flushSync();
		expect(button().disabled).toBe(false);
	});

	it('warns when the frame loads a page, which is never the download', async () => {
		watchSubmit();
		await open();
		await protect();
		const frame = document.querySelector('iframe')!;
		// The first blank page of the frame is not an answer.
		frame.dispatchEvent(new Event('load'));
		flushSync();
		expect(document.querySelector('[data-export-sent]')).toBeNull();
		fill(PHRASE);
		form().requestSubmit();
		flushSync();
		frame.dispatchEvent(new Event('load'));
		flushSync();
		const note = document.querySelector('[data-export-sent]')!;
		expect(note.getAttribute('data-export-sent')).toBe('failed');
		expect(note.getAttribute('role')).toBe('alert');
		expect(note.textContent?.trim()).toBe(m.my_data_export_starting());
	});
});

describe('the summary of an import', () => {
	it('shows each account, the interruption, and the lists', async () => {
		const report = readReport({
			mode: 'merge',
			cancelled: false,
			interrupted: true,
			unknown: true,
			files: { state: 'partial', reason: 'interrupted', added: 5 },
			addons: [
				{
					id: 'notes',
					state: 'imported',
					added: 42,
					unchanged: 3,
					skipped: [{ name: 'Brouillon', reason: 'empty' }],
					simplified: [{ name: 'Plan', lost: ['nested_folder'] }],
					more: 2
				},
				{ id: 'reminders', state: 'not_added' }
			]
		})!;
		mounted.push(
			mount(ImportReportView, { target: document.body, props: { report, name: 'a.zip' } })
		);
		await settle();
		const root = document.querySelector('[data-report]')!;
		expect(root.querySelector('[data-interrupted]')?.textContent?.trim()).toBe(
			m.my_data_report_interrupted()
		);
		expect(root.querySelector('[data-unknown]')).not.toBeNull();
		expect(root.querySelector('[data-cancelled]')).toBeNull();
		expect(root.querySelector('[data-addon="notes"]')?.textContent).toContain(
			m.my_data_n_added({ n: 42 })
		);
		expect(root.querySelector('[data-addon="reminders"]')?.textContent).toBe(
			m.my_data_addon_state_not_added()
		);
		expect(root.querySelector('[data-skipped]')?.textContent).toContain('Brouillon');
		expect(root.querySelector('[data-simplified]')?.textContent).toContain('Plan');
		expect(root.querySelector('[data-more]')?.textContent?.trim()).toBe(
			m.my_data_report_more({ n: 2 })
		);
	});
});

describe('the dialog that picks an archive in the personal space', () => {
	const space = {
		id: 1,
		kind: 'personal',
		name: 'alex',
		readOnly: false,
		access: 'manage'
	} as unknown as Space;
	const node = (id: string, name: string, isDir: boolean) =>
		({ id, name, isDir, spaceId: 1, parentId: null, size: 0 }) as unknown as FileNode;
	const listing = (children: FileNode[]) =>
		({
			space,
			folder: null,
			path: [],
			access: 'manage',
			children
		}) as unknown as ChildrenResponse;

	beforeEach(() => {
		vi.spyOn(api, 'listSpaces').mockResolvedValue({ spaces: [space] } as never);
		vi.spyOn(api, 'listRoot').mockResolvedValue(
			listing([
				node('d1', 'Sauvegardes', true),
				node('f1', 'orrby-alex.zip', false),
				node('f2', 'photo.png', false)
			])
		);
		vi.spyOn(api, 'listFolder').mockResolvedValue(
			listing([node('f3', 'ancienne.zip.age', false)])
		);
	});

	async function open(onpick = vi.fn()) {
		mounted.push(
			mount(PickHost as Component<{ onpick: typeof onpick }>, {
				target: document.body,
				props: { onpick }
			})
		);
		const opener = document.getElementById('opener') as HTMLButtonElement;
		opener.focus();
		opener.click();
		await settle();
		return { opener, onpick };
	}
	const dialog = () => document.querySelector<HTMLElement>('[role="dialog"][data-state="open"]');
	const tabbables = (root: HTMLElement) =>
		[...root.querySelectorAll<HTMLElement>('button, input, a[href], [tabindex]')].filter(
			(n) => !n.hasAttribute('disabled') && n.getAttribute('tabindex') !== '-1'
		);

	it('lists the folders and the archives only, and puts the focus on the first control', async () => {
		await open();
		const names = [...dialog()!.querySelectorAll('[data-pick-list] li')].map((li) =>
			li.textContent?.trim()
		);
		expect(names).toEqual(['Sauvegardes', 'orrby-alex.zip']);
		expect(dialog()!.contains(document.activeElement)).toBe(true);
		expect(document.activeElement).toBe(tabbables(dialog()!)[0]);
	});

	it('keeps Tab inside', async () => {
		await open();
		const controls = tabbables(dialog()!);
		controls.at(-1)!.focus();
		key(controls.at(-1)!, 'Tab');
		await settle();
		expect(dialog()!.contains(document.activeElement)).toBe(true);
	});

	it('closes on Escape and gives the focus back to its button', async () => {
		const { opener } = await open();
		key(document.activeElement!, 'Escape');
		await settle();
		expect(dialog()).toBeNull();
		expect(document.activeElement).toBe(opener);
	});

	it('goes into a folder and back, and hands over the archive chosen', async () => {
		const { onpick } = await open();
		dialog()!
			.querySelector<HTMLButtonElement>(
				'[aria-label="' + m.my_data_pick_open({ name: 'Sauvegardes' }) + '"]'
			)!
			.click();
		await settle();
		expect(dialog()!.querySelector('[data-trail]')?.textContent).toContain('Sauvegardes');
		dialog()!
			.querySelector<HTMLButtonElement>(
				'[aria-label="' + m.my_data_pick_choose({ name: 'ancienne.zip.age' }) + '"]'
			)!
			.click();
		await settle();
		expect(onpick).toHaveBeenCalledExactlyOnceWith({ id: 'f3', name: 'ancienne.zip.age' });
		expect(dialog()).toBeNull();
	});
});
