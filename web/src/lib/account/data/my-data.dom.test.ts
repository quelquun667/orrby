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
 * "My data" in the browser: the protected export (busy, refusals, the
 * exports turned off), the summary of an import, and the keyboard and focus
 * of the dialog that picks an archive in the personal space.
 */
let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	session.canExport = false;
	vi.restoreAllMocks();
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

	it('waits for 12 characters and the same phrase twice before it sends', async () => {
		const send = vi.spyOn(api.myData, 'exportProtected');
		await open();
		await protect();
		expect(button().disabled).toBe(true);
		type('my-data-passphrase', 'court');
		type('my-data-passphrase-confirm', 'court');
		expect(button().disabled).toBe(true);
		expect(document.body.textContent).toContain(m.my_data_err_too_short());
		type('my-data-passphrase', PHRASE);
		type('my-data-passphrase-confirm', `${PHRASE}!`);
		expect(button().disabled).toBe(true);
		expect(document.body.textContent).toContain(m.my_data_err_mismatch());
		expect(send).not.toHaveBeenCalled();
	});

	it('sends the passphrase, saves the archive, and forgets the phrase', async () => {
		const send = vi.spyOn(api.myData, 'exportProtected').mockResolvedValue({
			blob: new Blob(['x']),
			filename: 'orrby-alex-2026-12-04.zip.age'
		});
		globalThis.URL.createObjectURL = vi.fn(() => 'blob:x');
		globalThis.URL.revokeObjectURL = vi.fn();
		const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
		await open();
		await protect();
		type('my-data-passphrase', PHRASE);
		type('my-data-passphrase-confirm', PHRASE);
		button().click();
		await settle();
		expect(send).toHaveBeenCalledExactlyOnceWith(PHRASE);
		expect(click).toHaveBeenCalledOnce();
		expect(document.querySelector('[data-export-saved]')).not.toBeNull();
		expect((document.getElementById('my-data-passphrase') as HTMLInputElement).value).toBe('');
	});

	it('says a busy server in a plain message, not as an error', async () => {
		vi.spyOn(api.myData, 'exportProtected').mockRejectedValue(
			new ApiError(503, 'busy', 'busy', { retryAfter: 2 })
		);
		await open();
		await protect();
		type('my-data-passphrase', PHRASE);
		type('my-data-passphrase-confirm', PHRASE);
		button().click();
		await settle();
		const notice = document.querySelector('[data-export-notice]')!;
		expect(notice.getAttribute('data-export-notice')).toBe('busy');
		expect(notice.getAttribute('role')).toBe('status');
		expect(notice.textContent?.trim()).toBe(m.my_data_err_busy());
		expect(document.querySelector('[role="alert"]')).toBeNull();
	});

	it('shows the refusals of the passphrase under its field', async () => {
		vi.spyOn(api.myData, 'exportProtected').mockRejectedValue(
			new ApiError(400, 'passphrase_invalid', 'invalid')
		);
		await open();
		await protect();
		type('my-data-passphrase', PHRASE);
		type('my-data-passphrase-confirm', PHRASE);
		button().click();
		await settle();
		const field = document.getElementById('my-data-passphrase')!;
		const describedBy = field.getAttribute('aria-describedby') ?? '';
		const errorText = [...document.querySelectorAll('[role="alert"], [id$="-error"]')]
			.map((node) => node.textContent)
			.join(' ');
		expect(errorText).toContain(m.my_data_err_invalid());
		expect(describedBy.length).toBeGreaterThan(0);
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
