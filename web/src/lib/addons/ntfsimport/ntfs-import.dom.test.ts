import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, type Space } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import { getLocale, setLocale } from '#lib/paraglide/runtime.js';
import type { ImportPreview } from './client.ts';
import Panel from './NtfsImportPanel.svelte';

/*
 * The import panel mounted for real over a fake fetch: personal spaces are
 * not offered, the preview shows each folder (entries, cut inheritance,
 * warnings, missing folders, unknown SIDs), "Apply" asks first with the
 * counts, sends the preview's fingerprint, and a 409 asks for a new preview.
 * The root of the share is shown but not applied unless the box "Replace also
 * the rights of the space root" is ticked (off by default): ticking it
 * previews again and the apply carries the same choice.
 */
let instance: object | null = null;

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

const preview: ImportPreview = {
	fingerprint: 'fp1',
	root: '\\\\files\\Shared',
	folders: [
		{
			path: 'Accounting',
			found: true,
			kept: false,
			cutInheritance: true,
			entries: [
				{
					kind: 'group',
					id: 3,
					name: 'Accounting',
					sid: 'S-1-5-21-1-2-3-1104',
					level: 'write'
				}
			],
			warnings: [
				{
					code: 'no_delete',
					sid: 'S-1-5-21-1-2-3-1106',
					name: 'Interns',
					rights: 'Read, Write',
					detail: ''
				}
			]
		},
		{
			path: 'Inbox',
			found: false,
			kept: false,
			cutInheritance: false,
			entries: [],
			warnings: []
		}
	],
	unknown: [{ sid: 'S-1-5-21-9-9-9-2000', name: 'Old', folders: ['Inbox'] }],
	missing: ['Inbox'],
	errors: [],
	folderCount: 1,
	entryCount: 1,
	refusals: [],
	manual: [],
	conflicts: [],
	rootManual: false,
	rootEmpty: false,
	blocked: false
};

const rootEntry = {
	kind: 'group' as const,
	id: 2,
	name: 'Everyone',
	sid: 'S-1-5-21-1-2-3-513',
	level: 'read' as const
};
const withRoot = (kept: boolean, fingerprint: string): ImportPreview => ({
	...preview,
	fingerprint,
	folderCount: kept ? 1 : 2,
	entryCount: kept ? 1 : 2,
	folders: [
		{
			path: '',
			found: true,
			kept,
			cutInheritance: false,
			entries: [rootEntry],
			warnings: []
		},
		...preview.folders
	]
});

const spaces = [
	{ id: 1, kind: 'personal', name: 'admin' },
	{ id: 200, kind: 'shared', name: 'Team' },
	{ id: 300, kind: 'mounted', name: 'Music' }
] as Space[];

function json(status: number, body: unknown) {
	return new Response(JSON.stringify(body), {
		status,
		headers: { 'Content-Type': 'application/json' }
	});
}

async function open(fetchFn: typeof fetch) {
	vi.spyOn(api, 'listSpaces').mockResolvedValue({ spaces } as Awaited<
		ReturnType<typeof api.listSpaces>
	>);
	instance = mount(Panel, { target: document.body, props: { addonId: 'ntfsimport', fetchFn } });
	await settle();
	const input = document.querySelector<HTMLInputElement>('#ntfsimport-file')!;
	Object.defineProperty(input, 'files', {
		configurable: true,
		value: [new File(['{}'], 'share.json')]
	});
	input.dispatchEvent(new Event('change', { bubbles: true }));
	const select = document.querySelector<HTMLSelectElement>('#ntfsimport-space')!;
	select.value = '200';
	select.dispatchEvent(new Event('change', { bubbles: true }));
	flushSync();
}

const button = (label: string) =>
	[...document.querySelectorAll<HTMLButtonElement>('button')].find(
		(b) => b.textContent?.trim() === label
	);

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('the import of Windows rights', () => {
	it('offers the team and mounted spaces only', async () => {
		await open(vi.fn());
		const options = [...document.querySelectorAll('#ntfsimport-space option')].map(
			(o) => o.textContent
		);
		expect(options).toEqual([m.ntfsimport_space_pick(), 'Team', 'Music']);
		expect(button(m.ntfsimport_preview())?.type).toBe('button');
	});

	it('shows the preview, then applies with the fingerprint after a confirmation', async () => {
		const fetchFn = vi
			.fn()
			.mockResolvedValueOnce(json(200, preview))
			.mockResolvedValueOnce(json(200, { ...preview, fingerprint: 'fp1' }));
		await open(fetchFn);
		button(m.ntfsimport_preview())!.click();
		await settle();
		expect(fetchFn.mock.calls[0][0]).toContain('/addons/ntfsimport/preview?space=200');
		expect(document.querySelector('#ntfsimport-summary')?.textContent).toContain(
			m.ntfsimport_summary({ folders: 1, entries: 1 })
		);
		const accounting = document.querySelector('[data-path="Accounting"]')!;
		expect(accounting.textContent).toContain(m.ntfsimport_cut());
		expect(accounting.textContent).toContain(`Accounting · ${m.access_level_write()}`);
		expect(accounting.querySelector('[data-warning="no_delete"]')?.textContent).toContain(
			m.ntfsimport_warn_no_delete()
		);
		expect(document.querySelector('[data-path="Inbox"]')?.textContent).toContain(
			m.ntfsimport_missing()
		);
		expect(document.querySelector('#ntfsimport-unknown')?.textContent).toContain(
			'S-1-5-21-9-9-9-2000'
		);

		button(m.ntfsimport_apply())!.click();
		await settle();
		expect(fetchFn).toHaveBeenCalledTimes(1);
		expect(document.querySelector('[role="alertdialog"]')?.textContent).toContain(
			m.ntfsimport_confirm({ folders: 1, entries: 1 })
		);
		expect(document.activeElement?.textContent?.trim()).toBe(m.ntfsimport_confirm_yes());
		button(m.ntfsimport_confirm_yes())!.click();
		await settle();
		expect(fetchFn.mock.calls[1][0]).toContain('/apply?space=200&fingerprint=fp1');
		expect(document.querySelector('#ntfsimport-message')?.textContent).toBe(
			m.ntfsimport_done({ folders: 1, entries: 1 })
		);
	});

	it('cancels back to the Apply button, and asks for a new preview on 409', async () => {
		const fetchFn = vi
			.fn()
			.mockResolvedValueOnce(json(200, preview))
			.mockResolvedValueOnce(
				json(409, { error: { code: 'rights_changed', message: 'changed' } })
			);
		await open(fetchFn);
		button(m.ntfsimport_preview())!.click();
		await settle();
		button(m.ntfsimport_apply())!.click();
		await settle();
		button(m.ntfsimport_cancel())!.click();
		await settle();
		expect(document.querySelector('[role="alertdialog"]')).toBeNull();
		expect(document.activeElement?.textContent?.trim()).toBe(m.ntfsimport_apply());
		button(m.ntfsimport_apply())!.click();
		await settle();
		button(m.ntfsimport_confirm_yes())!.click();
		await settle();
		expect(document.querySelector('#ntfsimport-message')?.textContent).toBe(
			m.ntfsimport_changed()
		);
		expect(document.querySelector('#ntfsimport-summary')).toBeNull();
	});

	it('has no root box when the file holds no root folder', async () => {
		await open(vi.fn().mockResolvedValueOnce(json(200, preview)));
		button(m.ntfsimport_preview())!.click();
		await settle();
		expect(document.querySelector('#ntfsimport-replace-root')).toBeNull();
		expect(document.querySelector('[data-kept]')).toBeNull();
	});

	it('shows the root without applying it: the box is off by default', async () => {
		const fetchFn = vi
			.fn()
			.mockResolvedValueOnce(json(200, withRoot(true, 'fp-off')))
			.mockResolvedValueOnce(json(200, withRoot(true, 'fp-off')));
		await open(fetchFn);
		button(m.ntfsimport_preview())!.click();
		await settle();
		const box = document.querySelector<HTMLInputElement>('#ntfsimport-replace-root')!;
		expect(box.type).toBe('checkbox');
		expect(box.checked).toBe(false);
		expect(box.closest('label')?.textContent).toContain(m.ntfsimport_replace_root());
		const root = document.querySelector('[data-path=""]')!;
		expect(root.textContent).toContain(`Everyone · ${m.access_level_read()}`);
		expect(root.querySelector('[data-kept]')?.textContent).toBe(m.ntfsimport_root_kept());
		expect(fetchFn.mock.calls[0][0]).not.toContain('replaceRoot');

		button(m.ntfsimport_apply())!.click();
		await settle();
		button(m.ntfsimport_confirm_yes())!.click();
		await settle();
		expect(fetchFn.mock.calls[1][0]).toContain('/apply?space=200&fingerprint=fp-off');
		expect(fetchFn.mock.calls[1][0]).not.toContain('replaceRoot');
	});

	it('previews again when the box is ticked, and applies with the same choice', async () => {
		const fetchFn = vi
			.fn()
			.mockResolvedValueOnce(json(200, withRoot(true, 'fp-off')))
			.mockResolvedValueOnce(json(200, withRoot(false, 'fp-on')))
			.mockResolvedValueOnce(json(200, withRoot(false, 'fp-on')));
		await open(fetchFn);
		button(m.ntfsimport_preview())!.click();
		await settle();
		document.querySelector<HTMLInputElement>('#ntfsimport-replace-root')!.click();
		await settle();
		expect(fetchFn.mock.calls[1][0]).toContain('/preview?space=200&replaceRoot=true');
		const box = document.querySelector<HTMLInputElement>('#ntfsimport-replace-root')!;
		expect(box.checked).toBe(true);
		expect(document.querySelector('[data-kept]')).toBeNull();
		expect(document.querySelector('#ntfsimport-summary')?.textContent).toContain(
			m.ntfsimport_summary({ folders: 2, entries: 2 })
		);

		button(m.ntfsimport_apply())!.click();
		await settle();
		button(m.ntfsimport_confirm_yes())!.click();
		await settle();
		expect(fetchFn.mock.calls[2][0]).toContain(
			'/apply?space=200&fingerprint=fp-on&replaceRoot=true'
		);
	});

	it('unticks the box for a new file', async () => {
		const fetchFn = vi
			.fn()
			.mockResolvedValueOnce(json(200, withRoot(true, 'fp-off')))
			.mockResolvedValueOnce(json(200, withRoot(false, 'fp-on')))
			.mockResolvedValueOnce(json(200, withRoot(true, 'fp-off')));
		await open(fetchFn);
		button(m.ntfsimport_preview())!.click();
		await settle();
		document.querySelector<HTMLInputElement>('#ntfsimport-replace-root')!.click();
		await settle();
		const input = document.querySelector<HTMLInputElement>('#ntfsimport-file')!;
		Object.defineProperty(input, 'files', { value: [new File(['{}'], 'other.json')] });
		input.dispatchEvent(new Event('change', { bubbles: true }));
		flushSync();
		button(m.ntfsimport_preview())!.click();
		await settle();
		expect(fetchFn.mock.calls[2][0]).not.toContain('replaceRoot');
		expect(document.querySelector<HTMLInputElement>('#ntfsimport-replace-root')!.checked).toBe(
			false
		);
	});

	it('says why applying is refused and keeps Apply off', async () => {
		const fetchFn = vi.fn().mockResolvedValueOnce(
			json(200, {
				...preview,
				refusals: ['export_incomplete'],
				conflicts: [['Docs', 'Docſ']],
				manual: [
					{ path: 'Accounting', reason: 'deny_group' },
					{ path: 'Payroll', reason: 'deny_unknown' },
					{ path: 'Archive', reason: 'invalid_rule' }
				],
				rootEmpty: true,
				blocked: true,
				unknown: [
					{ sid: 'S-1-5-21-1-2-3-500', name: 'PC\\admin', reason: 'local', folders: [''] }
				]
			})
		);
		await open(fetchFn);
		button(m.ntfsimport_preview())!.click();
		await settle();
		const blocked = document.querySelector('#ntfsimport-blocked')!;
		expect(blocked.getAttribute('role')).toBe('alert');
		expect(blocked.textContent).toContain(m.ntfsimport_refusal_export_incomplete());
		expect(blocked.textContent).toContain(
			m.ntfsimport_blocked_conflict({ paths: 'Docs · Docſ' })
		);
		expect(document.querySelector('#ntfsimport-manual')?.textContent).toContain(
			m.ntfsimport_manual_deny_group()
		);
		expect(document.querySelector('#ntfsimport-manual')?.textContent).toContain(
			m.ntfsimport_manual_deny_unknown()
		);
		expect(document.querySelector('#ntfsimport-manual')?.textContent).toContain(
			m.ntfsimport_manual_invalid_rule()
		);
		expect(document.querySelector('#ntfsimport-root-empty')?.textContent).toContain(
			m.ntfsimport_root_empty()
		);
		// As shown: the browser collapses the template's line breaks into one space.
		expect(
			document.querySelector('#ntfsimport-unknown')?.textContent?.replace(/\s+/g, ' ')
		).toContain(`(S-1-5-21-1-2-3-500) · ${m.ntfsimport_unknown_reason_local()}`);
		expect(button(m.ntfsimport_apply())?.disabled).toBe(true);
	});

	it('marks a locked folder as locked and cut, whatever it did under Windows', async () => {
		const folder = (path: string, cutInheritance: boolean) => ({
			path,
			found: true,
			kept: false,
			cutInheritance,
			entries: [],
			warnings: []
		});
		const fetchFn = vi.fn().mockResolvedValueOnce(
			json(200, {
				...preview,
				folders: [folder('Payroll', false), folder('Docs', false), folder('Cut', true)],
				manual: [{ path: 'Payroll', reason: 'deny_group' }]
			})
		);
		await open(fetchFn);
		button(m.ntfsimport_preview())!.click();
		await settle();
		const card = (path: string) => document.querySelector(`li[data-path="${path}"]`)!;
		const payroll = card('Payroll');
		expect(payroll.querySelector('[data-locked]')?.textContent).toBe(m.ntfsimport_locked());
		expect(payroll.textContent).toContain(m.ntfsimport_cut());
		expect(payroll.querySelector('[data-locked-hint]')?.textContent?.trim()).toBe(
			m.ntfsimport_locked_hint()
		);
		expect(payroll.textContent).not.toContain(m.ntfsimport_no_entry());
		// A folder not locked keeps its own words.
		expect(card('Docs').querySelector('[data-locked]')).toBeNull();
		expect(card('Docs').textContent).not.toContain(m.ntfsimport_cut());
		expect(card('Docs').textContent).toContain(m.ntfsimport_no_entry());
		expect(card('Cut').textContent).toContain(m.ntfsimport_cut());
		expect(card('Cut').querySelector('[data-locked]')).toBeNull();
	});

	it('names each level as the rights window does', async () => {
		const entry = (level: 'drop' | 'read' | 'write' | 'full', id: number) => ({
			kind: 'user' as const,
			id,
			name: `user${id}`,
			sid: `S-1-5-21-1-2-3-${id}`,
			level
		});
		const fetchFn = vi.fn().mockResolvedValueOnce(
			json(200, {
				...preview,
				folders: [
					{
						path: 'Levels',
						found: true,
						kept: false,
						cutInheritance: false,
						entries: [
							entry('drop', 1),
							entry('read', 2),
							entry('write', 3),
							entry('full', 4)
						],
						warnings: []
					}
				]
			})
		);
		await open(fetchFn);
		button(m.ntfsimport_preview())!.click();
		await settle();
		const shown = [...document.querySelectorAll('li[data-path="Levels"] [data-entry]')].map(
			(e) => e.textContent?.replace(/^.* · /, '')
		);
		expect(shown).toEqual([
			m.access_level_drop(),
			m.access_level_read(),
			m.access_level_write(),
			m.access_level_full()
		]);
	});

	it('names the levels in French as the rights window does', async () => {
		const before = getLocale();
		setLocale('fr', { reload: false });
		try {
			const fetchFn = vi.fn().mockResolvedValueOnce(
				json(200, {
					...preview,
					folders: [
						{
							path: 'Levels',
							found: true,
							kept: false,
							cutInheritance: false,
							entries: ['drop', 'read', 'write', 'full'].map((level, i) => ({
								kind: 'user' as const,
								id: i + 1,
								name: `user${i}`,
								sid: `S-1-5-21-1-2-3-${i}`,
								level: level as 'drop'
							})),
							warnings: []
						}
					]
				})
			);
			await open(fetchFn);
			button(m.ntfsimport_preview())!.click();
			await settle();
			const shown = [...document.querySelectorAll('li[data-path="Levels"] [data-entry]')].map(
				(e) => e.textContent?.replace(/^.* · /, '')
			);
			expect(shown).toEqual(['Dépôt seulement', 'Lecture', 'Modification', 'Contrôle total']);
		} finally {
			setLocale(before, { reload: false });
		}
	});
});
