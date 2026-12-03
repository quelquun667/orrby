import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import { createMockApi } from '#lib/api/mock.ts';
import type { Api, StorageReport } from '#lib/api/types.ts';
import { SpacesStore, spaces } from '#lib/files/spaces.svelte.ts';
import { formatBytes } from '#lib/i18n/format.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';
import { extensionTotals } from '#lib/storage/page-model.ts';
import { StoragePageStore } from '#lib/storage/page.svelte.ts';
import StoragePage from './StoragePage.svelte';

/*
 * The Storage page on Alex's demo archives: every figure on screen is the
 * API's, the folders can be gone down into, a group of duplicates never loses
 * every copy, a trash from the page moves the numbers, and each state has its
 * screen.
 */
const NBSP = ' ';
const size = (bytes: number) => formatBytes(bytes, getLocale());
const count = (n: number) => n.toLocaleString(getLocale());

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	spaces.list = [];
	vi.restoreAllMocks();
});

const wait = async (ms = 30) => {
	await new Promise((resolve) => setTimeout(resolve, ms));
	flushSync();
};

async function mockApi(): Promise<Api> {
	let saved: string | null = null;
	const api = createMockApi({
		latencyMs: 0,
		now: () => Date.parse('2026-11-18T12:00:00Z'),
		preset: 'ready',
		demoCleanup: true,
		storage: { getItem: () => saved, setItem: (_k, value) => (saved = value) }
	});
	// The demo is set up by the first call: one call first, so two at once do not race.
	spaces.list = (await api.listSpaces()).spaces;
	return api;
}

async function show(api: Api, spaceId?: number) {
	const store = new StoragePageStore(api, new SpacesStore(api));
	const onselectspace = vi.fn();
	mounted.push(
		mount(StoragePage, { target: document.body, props: { store, spaceId, onselectspace } })
	);
	await wait();
	return { store, onselectspace };
}

const q = <T extends Element = HTMLElement>(selector: string) =>
	document.querySelector<T>(selector)!;
const text = (el: Element | null) => (el?.textContent ?? '').replace(/[ \t\r\n]+/g, ' ').trim();

describe('the figures of the page are the API’s', () => {
	it('shows the total, the files, each category and the quota line', async () => {
		const api = await mockApi();
		const report = await api.storageReport();
		await show(api);
		const [number, unit] = size(report.totalBytes).split(NBSP);
		expect(text(q('[data-total]'))).toBe(number);
		expect(text(q('[data-total]').nextElementSibling)).toBe(unit);
		expect(text(q('[data-total-files]'))).toContain(
			m.stp_files_count({ count: report.totalFiles })
		);
		for (const c of report.categories.filter((c) => c.bytes > 0 || c.files > 0)) {
			const row = text(q(`[data-category="${c.category}"]`));
			expect(row).toContain(size(c.bytes));
			expect(row).toContain(m.stp_files_count({ count: c.files }));
		}
		// Every category with something is there, and only those.
		expect(document.querySelectorAll('[data-category]')).toHaveLength(
			report.categories.filter((c) => c.bytes > 0 || c.files > 0).length
		);
	});

	it('lists every extension with its files and bytes, and the total row', async () => {
		const api = await mockApi();
		const report = await api.storageReport();
		await show(api);
		// Eight rows first, the others behind "Show the other N".
		const first = report.extensions.slice(0, 8);
		for (const e of first) {
			const row = text(q(`tr[data-extension="${e.extension}"]`));
			expect(row).toContain(count(e.files));
			expect(row).toContain(size(e.bytes));
		}
		const totals = extensionTotals(report.extensions);
		const foot = text(q('tfoot tr'));
		expect(foot).toContain(count(totals.files));
		expect(foot).toContain(size(totals.bytes));
	});

	it('lists the biggest folders and the files at the root with their sizes', async () => {
		const api = await mockApi();
		const report = await api.storageReport();
		await show(api);
		for (const folder of report.folders) {
			const row = text(q(`[data-item-id="${folder.id}"]`));
			expect(row).toContain(folder.name);
			expect(row).toContain(size(folder.totalBytes));
			expect(row).toContain(m.stp_files_count({ count: folder.totalFiles }));
		}
		if (report.rootFiles.files > 0) {
			const row = text(q('[data-root-files]'));
			expect(row).toContain(size(report.rootFiles.bytes));
			expect(row).toContain(m.stp_files_count({ count: report.rootFiles.files }));
		}
	});

	it('lists the biggest files, old files and duplicates as the API counted them', async () => {
		const api = await mockApi();
		const report = await api.storageReport({ olderThan: '1y' });
		const dups = await api.storageDuplicates();
		await show(api);
		const biggest = q(`table[aria-label="${m.stp_files_list()}"]`);
		for (const file of report.biggestFiles.slice(0, 10)) {
			const row = text(biggest.querySelector(`[data-file-id="${file.id}"]`));
			expect(row).toContain(file.name);
			expect(row).toContain(size(file.size));
		}
		expect(text(q('[data-old-summary]'))).toBe(
			m.stp_old_summary({
				files: m.stp_files_count({ count: report.old.files }),
				size: size(report.old.bytes)
			})
		);
		expect(text(q('[data-dup-summary]'))).toBe(
			m.stp_dup_summary({ size: size(dups.wastedBytes) })
		);
		expect(document.querySelectorAll('[data-group]')).toHaveLength(dups.groups.length);
		// A file still waiting for its hash is told, not hidden.
		expect(text(q('[data-dup-hashing]'))).toBe(m.stp_dup_hashing({ count: dups.hashing }));
	});

	it('asks the report again for 2 and 5 years and shows the new old files', async () => {
		const api = await mockApi();
		const spy = vi.spyOn(api, 'storageReport');
		await show(api);
		for (const age of ['2y', '5y'] as const) {
			const label = m[`stp_old_${age}`]();
			[...document.querySelectorAll('button')].find((b) => text(b) === label)!.click();
			await wait();
			expect(spy).toHaveBeenLastCalledWith(expect.objectContaining({ olderThan: age }));
			const report = await api.storageReport({ olderThan: age });
			expect(text(q('[data-old-summary]'))).toBe(
				m.stp_old_summary({
					files: m.stp_files_count({ count: report.old.files }),
					size: size(report.old.bytes)
				})
			);
		}
	});
});

describe('going down into folders', () => {
	it('shows what is inside, with a breadcrumb that goes back up', async () => {
		const api = await mockApi();
		const report = await api.storageReport();
		await show(api);
		const archives = report.folders[0];
		q(`[data-item-id="${archives.id}"] button`).click();
		await wait();
		const inside = await api.storageFolder(archives.id);
		const crumbs = q(`nav[aria-label="${m.stp_crumb_label()}"]`);
		expect(text(crumbs)).toContain(archives.name);
		expect(crumbs.querySelector('[aria-current="location"]')?.textContent).toBe(archives.name);
		for (const child of inside.children) {
			const row = text(q(`[data-item-id="${child.id}"]`));
			expect(row).toContain(child.name);
			expect(row).toContain(size(child.totalBytes));
		}
		// One level further, then back to the root by the first crumb.
		const sub = inside.children.find((c) => c.isDir)!;
		q(`[data-item-id="${sub.id}"] button`).click();
		await wait();
		expect(text(crumbs)).toContain(sub.name);
		crumbs.querySelector('button')!.click();
		await wait();
		for (const folder of report.folders)
			expect(q(`[data-item-id="${folder.id}"]`)).toBeTruthy();
		expect(crumbs.querySelector('button')).toBeNull();
	});

	it('tells a folder that cannot be read, and keeps the breadcrumb to go back', async () => {
		const api = await mockApi();
		const report = await api.storageReport();
		await show(api);
		vi.spyOn(api, 'storageFolder').mockRejectedValue(new ApiError(500, 'unknown', 'oops'));
		q(`[data-item-id="${report.folders[0].id}"] button`).click();
		await wait();
		expect(text(q('[role="alert"]'))).toBe(m.stp_folder_error());
	});
});

describe('filtering the biggest files on an extension', () => {
	it('keeps only that extension, tells it, and lifts the filter', async () => {
		const api = await mockApi();
		const report = await api.storageReport();
		await show(api);
		const pdf = [
			...document.querySelectorAll('tr[data-extension="pdf"] button')
		][0] as HTMLElement;
		pdf.click();
		await wait();
		expect(text(q('[data-filter]'))).toContain(m.stp_filtered({ extension: '.pdf' }));
		const biggest = q(`table[aria-label="${m.stp_files_list()}"]`);
		const shown = [...biggest.querySelectorAll('[data-file-id]')].map((r) =>
			r.getAttribute('data-file-id')
		);
		expect(shown.sort()).toEqual(
			report.biggestFiles
				.filter((f) => f.name.toLowerCase().endsWith('.pdf'))
				.map((f) => f.id)
				.sort()
		);
		const clear = [...document.querySelectorAll<HTMLElement>('[data-filter] button')].find(
			(b) => text(b) === m.stp_filter_clear()
		);
		clear!.click();
		await wait();
		expect(document.querySelector('[data-filter]')).toBeNull();
	});
});

describe('duplicates', () => {
	it('lets a group keep one copy: the last copy that is not ticked cannot be ticked', async () => {
		const api = await mockApi();
		const dups = await api.storageDuplicates();
		const { store } = await show(api);
		const group = dups.groups[0];
		const groupEl = () => document.querySelectorAll('[data-group]')[0];
		const [a, b] = [...groupEl().querySelectorAll<HTMLInputElement>('input[type="checkbox"]')];
		expect(a.disabled).toBe(false);
		a.click();
		await wait();
		// The other copy of a pair is the one that stays: its box is locked.
		const [, locked] = [
			...groupEl().querySelectorAll<HTMLInputElement>('input[type="checkbox"]')
		];
		expect(locked.disabled).toBe(true);
		expect(b.isConnected).toBe(true);
		expect(store.pickedIn(group)).toEqual([group.copies[0].id]);
		// The button says how many go to the trash.
		expect(text(groupEl().querySelector('button.bg-destructive'))).toBe(
			m.stp_dup_trash({ count: 1 })
		);
	});

	it('"Keep this one" ticks the other copies; trashing sends only those', async () => {
		const api = await mockApi();
		const dups = await api.storageDuplicates();
		await show(api);
		const group = dups.groups[1];
		const trash = vi.spyOn(api, 'trashNode');
		const keep = [
			...document.querySelectorAll('[data-group]')[1].querySelectorAll('button')
		].filter((b) => text(b) === m.stp_dup_keep())[1];
		keep.click();
		await wait();
		const destructive = document
			.querySelectorAll('[data-group]')[1]
			.querySelector<HTMLButtonElement>('button.bg-destructive')!;
		expect(text(destructive)).toBe(m.stp_dup_trash({ count: group.copies.length - 1 }));
		destructive.click();
		await wait();
		expect(trash).toHaveBeenCalledTimes(group.copies.length - 1);
		expect(trash).not.toHaveBeenCalledWith(group.copies[1].id);
		// What is left is a single file: the group is gone from the page.
		expect(document.querySelectorAll('[data-group]')).toHaveLength(dups.groups.length - 1);
		const after = await api.storageDuplicates();
		expect(text(q('[data-dup-summary]'))).toBe(
			m.stp_dup_summary({ size: size(after.wastedBytes) })
		);
	});
});

describe('trashing from the page', () => {
	it('moves the file to the trash line and every figure follows the API', async () => {
		const api = await mockApi();
		const before = await api.storageReport();
		await show(api);
		const file = before.biggestFiles[0];
		const biggest = () => q(`table[aria-label="${m.stp_files_list()}"]`);
		biggest()
			.querySelector<HTMLButtonElement>(
				`button[aria-label="${m.stp_action_trash_named({ name: file.name })}"]`
			)!
			.click();
		await wait(60);
		const after = await api.storageReport();
		expect(biggest().querySelector(`[data-file-id="${file.id}"]`)).toBeNull();
		for (const c of after.categories.filter((c) => c.bytes > 0 || c.files > 0)) {
			const row = text(q(`[data-category="${c.category}"]`));
			expect(row).toContain(size(c.bytes));
			expect(row).toContain(m.stp_files_count({ count: c.files }));
		}
		const trash = (r: StorageReport) => r.categories.find((c) => c.category === 'trash')!;
		expect(trash(after).bytes).toBe(trash(before).bytes + file.size);
		const totals = extensionTotals(after.extensions);
		expect(text(q('tfoot tr'))).toContain(size(totals.bytes));
		expect(text(q('[data-trash-note]'))).toContain(
			m.stp_trash_note({ size: size(trash(after).bytes) })
		);
	});
});

describe('states', () => {
	it('shows the loading state while the report is on its way', async () => {
		const api = await mockApi();
		vi.spyOn(api, 'storageReport').mockReturnValue(new Promise(() => {}));
		await show(api);
		expect(q('[role="status"][aria-busy="true"]').textContent).toContain(m.stp_loading());
		expect(document.querySelector('[data-total]')).toBeNull();
	});

	it('tells a partial answer and offers to analyze again', async () => {
		const api = await mockApi();
		const real = await api.storageReport();
		const spy = vi.spyOn(api, 'storageReport').mockResolvedValue({ ...real, partial: true });
		await show(api);
		const banner = q('[data-partial]');
		expect(text(banner)).toContain(m.stp_partial_title());
		spy.mockResolvedValue({ ...real, partial: false });
		banner.querySelector('button')!.click();
		await wait();
		expect(document.querySelector('[data-partial]')).toBeNull();
	});

	it('shows an empty space as empty, with no figures', async () => {
		const api = await mockApi();
		const real = await api.storageReport();
		vi.spyOn(api, 'storageReport').mockResolvedValue({
			...real,
			categories: real.categories.map((c) => ({ ...c, bytes: 0, files: 0 })),
			totalBytes: 0,
			totalFiles: 0,
			extensions: [],
			biggestFiles: [],
			folders: [],
			rootFiles: { files: 0, bytes: 0 },
			old: { ...real.old, files: 0, bytes: 0, biggest: [] }
		});
		await show(api);
		expect(text(q('[role="status"]'))).toContain(m.stp_empty_title());
		expect(document.querySelector('[data-total]')).toBeNull();
	});

	it('says why it failed and tries again', async () => {
		const api = await mockApi();
		const real = await api.storageReport();
		const spy = vi
			.spyOn(api, 'storageReport')
			.mockRejectedValue(new ApiError(500, 'unknown', 'oops'));
		await show(api);
		expect(text(q('[role="alert"]'))).toContain(m.stp_error_title());
		spy.mockResolvedValue(real);
		[...document.querySelectorAll('button')].find((b) => text(b) === m.action_retry())!.click();
		await wait();
		expect(document.querySelector('[role="alert"]')).toBeNull();
		expect(document.querySelector('[data-total]')).toBeTruthy();
	});

	it('tells an offline space and an unknown one in their own words', async () => {
		const api = await mockApi();
		const spy = vi
			.spyOn(api, 'storageReport')
			.mockRejectedValue(new ApiError(503, 'space_offline', 'offline'));
		await show(api);
		expect(text(q('[role="alert"]'))).toContain(m.stp_offline_title());
		document.body.innerHTML = '';
		spy.mockRejectedValue(new ApiError(404, 'not_found', 'none'));
		await show(api, 999);
		expect(text(document.querySelector('[role="alert"]'))).toContain(m.stp_not_found_title());
	});

	it('says the duplicates could not be looked up, and still shows the rest', async () => {
		const api = await mockApi();
		vi.spyOn(api, 'storageDuplicates').mockRejectedValue(new Error('network'));
		await show(api);
		expect(document.body.textContent).toContain(m.stp_dup_error());
		expect(document.querySelector('[data-total]')).toBeTruthy();
	});
});

describe('the space selector', () => {
	// The mock gives an administrator the team spaces too (as the server does):
	// these cases start from the personal space alone.
	const ownOnly = () => (spaces.list = spaces.list.filter((s) => s.kind === 'personal'));

	it('is not shown for a single space', async () => {
		const api = await mockApi();
		ownOnly();
		await show(api);
		expect(document.querySelector('select')).toBeNull();
	});

	it('lists the spaces, has the current one chosen, and tells which one is picked', async () => {
		const api = await mockApi();
		ownOnly();
		const team = {
			...spaces.list[0],
			id: 99,
			kind: 'shared',
			name: 'Films'
		} as (typeof spaces.list)[0];
		spaces.list = [...spaces.list, team];
		const { onselectspace } = await show(api);
		const select = q<HTMLSelectElement>('select');
		expect([...select.options].map((o) => o.textContent)).toEqual([m.nav_my_files(), 'Films']);
		expect(select.value).toBe(String(spaces.list[0].id));
		select.value = '99';
		select.dispatchEvent(new Event('change', { bubbles: true }));
		expect(onselectspace).toHaveBeenCalledWith(99);
	});
});
