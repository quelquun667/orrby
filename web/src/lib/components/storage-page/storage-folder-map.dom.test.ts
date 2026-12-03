import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { createMockApi } from '#lib/api/mock.ts';
import type { Api, StorageFolderResponse, StorageItem } from '#lib/api/types.ts';
import { SpacesStore, spaces } from '#lib/files/spaces.svelte.ts';
import { formatBytes } from '#lib/i18n/format.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';
import { StoragePageStore } from '#lib/storage/page.svelte.ts';
import { MIN_SHARE } from '#lib/storage/treemap.ts';
import StoragePage from './StoragePage.svelte';

/*
 * The folder map of the Storage page on Alex's demo archives: one rectangle
 * per child with a name that says its size and share, one Tab stop and the
 * arrow keys inside, a click that goes down, and the list under it as the
 * plain equivalent.
 */
let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	spaces.list = [];
	vi.restoreAllMocks();
});

const wait = async (ms = 40) => {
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
	spaces.list = (await api.listSpaces()).spaces;
	return api;
}

async function show(api: Api) {
	const store = new StoragePageStore(api, new SpacesStore(api));
	mounted.push(
		mount(StoragePage, {
			target: document.body,
			props: { store, spaceId: undefined, onselectspace: vi.fn() }
		})
	);
	// The map is a chunk of its own, loaded once the section has something to draw.
	await vi.waitFor(() => expect(document.querySelector('[data-map]')).toBeTruthy(), {
		timeout: 3000
	});
	await wait(10);
	return store;
}

const cells = () => [...document.querySelectorAll<HTMLElement>('[data-map-id]')];
const cell = (id: string) => document.querySelector<HTMLElement>(`[data-map-id="${id}"]`)!;
const size = (bytes: number) => formatBytes(bytes, getLocale());
const percentOf = (part: number, whole: number) =>
	new Intl.NumberFormat(getLocale(), { style: 'percent', maximumFractionDigits: 1 }).format(
		part / whole
	);
const key = (el: Element, name: string) =>
	el.dispatchEvent(new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true }));
const px = (el: HTMLElement, side: 'width' | 'height') => parseFloat(el.style[side]);

const item = (id: string, totalBytes: number, isDir = true): StorageItem =>
	({
		id,
		name: `item-${id}`,
		isDir,
		parentId: 'f',
		mime: isDir ? '' : 'application/pdf',
		totalBytes,
		totalFiles: 1,
		size: totalBytes
	}) as unknown as StorageItem;

/** Goes down into the first folder of the demo, which answers with these children. */
async function inFolder(children: StorageItem[]) {
	const api = await mockApi();
	const report = await api.storageReport();
	const real = await api.storageFolder(report.folders[0].id);
	const response: StorageFolderResponse = {
		...real,
		children,
		folder: { ...real.folder, totalBytes: children.reduce((s, c) => s + c.totalBytes, 0) }
	};
	vi.spyOn(api, 'storageFolder').mockResolvedValue(response);
	await show(api);
	cell(report.folders[0].id).click();
	await wait(100);
	return response;
}

const MB = 1_000_000;
// Eight children, from 500 MB down to 40 MB: enough rectangles to move between.
const EIGHT = [500, 300, 200, 150, 100, 80, 60, 40].map((mb, i) => item(`k${i}`, mb * MB));

describe('the map of the top level', () => {
	it('draws a rectangle for each folder big enough, named with its size and share', async () => {
		const api = await mockApi();
		const report = await api.storageReport();
		await show(api);
		const whole = report.folders.reduce((s, f) => s + f.totalBytes, report.rootFiles.bytes);
		expect(document.querySelector('[data-map]')).toBeTruthy();
		const drawn = report.folders.filter((f) => f.totalBytes / whole >= MIN_SHARE);
		expect(drawn.length).toBeGreaterThan(0);
		expect(cells().map((c) => c.dataset.mapId)).toEqual(drawn.map((f) => f.id));
		for (const folder of drawn) {
			expect(cell(folder.id).getAttribute('aria-label')).toBe(
				m.stp_map_folder({
					name: folder.name,
					size: size(folder.totalBytes),
					share: percentOf(folder.totalBytes, whole)
				})
			);
		}
		// Every rectangle that does something is a real button or link.
		for (const c of cells()) expect(['BUTTON', 'A']).toContain(c.tagName);
	});

	it('leaves the folders that are too small to the list, and says so', async () => {
		const api = await mockApi();
		const report = await api.storageReport();
		await show(api);
		const whole = report.folders.reduce((s, f) => s + f.totalBytes, report.rootFiles.bytes);
		const small = report.folders.filter(
			(f) => f.totalBytes > 0 && f.totalBytes / whole < MIN_SHARE
		);
		expect(small.length).toBeGreaterThan(0);
		for (const f of small) {
			expect(document.querySelector(`[data-map-id="${f.id}"]`)).toBeNull();
			expect(document.querySelector(`li[data-item-id="${f.id}"]`)).toBeTruthy();
		}
		expect(document.querySelector('[data-map]')!.parentElement!.textContent).toContain(
			m.stp_map_small()
		);
	});

	it('draws the files at the root as a rectangle that does nothing, sized like the rest', async () => {
		const api = await mockApi();
		const report = await api.storageReport();
		await show(api);
		const root = document.querySelector<HTMLElement>('[data-map-static]')!;
		const whole = report.folders.reduce((s, f) => s + f.totalBytes, report.rootFiles.bytes);
		expect(report.rootFiles.bytes).toBeGreaterThan(0);
		expect(root.getAttribute('role')).toBe('img');
		expect(root.getAttribute('aria-label')).toBe(
			m.stp_map_plain({
				name: m.stp_root_files(),
				size: size(report.rootFiles.bytes),
				share: percentOf(report.rootFiles.bytes, whole)
			})
		);
		expect(root.matches('button, a, [tabindex]')).toBe(false);
		// The folder is the bigger of the two, so it has the bigger rectangle.
		const big = cell(report.folders[0].id);
		expect(report.folders[0].totalBytes).toBeGreaterThan(report.rootFiles.bytes);
		expect(px(big, 'width') * px(big, 'height')).toBeGreaterThan(
			px(root, 'width') * px(root, 'height')
		);
	});

	it('leaves the list in place as the plain equivalent', async () => {
		const api = await mockApi();
		const report = await api.storageReport();
		await show(api);
		for (const folder of report.folders)
			expect(document.querySelector(`li[data-item-id="${folder.id}"]`)).toBeTruthy();
	});
});

describe('the keyboard', () => {
	it('is one Tab stop, on the biggest rectangle', async () => {
		await inFolder(EIGHT);
		expect(cells()).toHaveLength(8);
		const stops = cells().filter((c) => c.tabIndex === 0);
		expect(stops).toHaveLength(1);
		expect(stops[0]).toBe(cells()[0]);
	});

	it('moves between rectangles with the arrows, reaches them all, and the Tab stop follows', async () => {
		await inFolder(EIGHT);
		const all = cells();
		// Press each arrow on each rectangle and follow the focus: every one must be reachable.
		const seen = new Set<string>([all[0].dataset.mapId!]);
		const queue = [all[0].dataset.mapId!];
		while (queue.length > 0) {
			const from = queue.shift()!;
			for (const name of ['ArrowRight', 'ArrowDown', 'ArrowLeft', 'ArrowUp']) {
				cell(from).focus();
				key(cell(from), name);
				await wait(2);
				const to = (document.activeElement as HTMLElement).dataset.mapId!;
				expect(cells().filter((c) => c.tabIndex === 0)).toEqual([document.activeElement]);
				if (!seen.has(to)) {
					seen.add(to);
					queue.push(to);
				}
			}
		}
		expect(seen.size).toBe(all.length);
	});

	it('goes the way of the arrow', async () => {
		await inFolder(EIGHT);
		const all = cells();
		const centre = (el: HTMLElement) => ({
			x: parseFloat(el.style.left) + px(el, 'width') / 2,
			y: parseFloat(el.style.top) + px(el, 'height') / 2
		});
		// Each axis is only compared with itself (percent of the width, or of the height).
		let moved = 0;
		for (const [name, axis, sign] of [
			['ArrowRight', 'x', 1],
			['ArrowLeft', 'x', -1],
			['ArrowDown', 'y', 1],
			['ArrowUp', 'y', -1]
		] as const) {
			for (const start of all) {
				start.focus();
				key(start, name);
				await wait(2);
				const end = document.activeElement as HTMLElement;
				if (end === start) continue;
				moved += 1;
				expect((centre(end)[axis] - centre(start)[axis]) * sign).toBeGreaterThan(0);
			}
		}
		expect(moved).toBeGreaterThan(8);
	});

	it('goes to the biggest with Home and to the smallest with End, and stays at an edge', async () => {
		await inFolder(EIGHT);
		const all = cells();
		all[0].focus();
		key(all[0], 'End');
		await wait(5);
		expect(document.activeElement).toBe(all.at(-1));
		key(document.activeElement!, 'Home');
		await wait(5);
		expect(document.activeElement).toBe(all[0]);
		// Nothing to the left of the biggest, which fills the first column.
		key(all[0], 'ArrowLeft');
		await wait(5);
		expect(document.activeElement).toBe(all[0]);
	});

	it('leaves the keys with a modifier alone', async () => {
		await inFolder(EIGHT);
		const all = cells();
		all[0].focus();
		all[0].dispatchEvent(
			new KeyboardEvent('keydown', {
				key: 'End',
				ctrlKey: true,
				bubbles: true,
				cancelable: true
			})
		);
		await wait(5);
		expect(document.activeElement).toBe(all[0]);
	});
});

describe('going down and back up', () => {
	it('a click goes down: the breadcrumb shows it, the map shows its children', async () => {
		const api = await mockApi();
		const report = await api.storageReport();
		await show(api);
		const archives = report.folders[0];
		cell(archives.id).click();
		await wait(100);
		const inside = await api.storageFolder(archives.id);
		const crumbs = document.querySelector(`nav[aria-label="${m.stp_crumb_label()}"]`)!;
		expect(crumbs.querySelector('[aria-current="location"]')?.textContent).toBe(archives.name);
		const whole = archives.totalBytes;
		expect(cells().map((c) => c.dataset.mapId)).toEqual(
			inside.children.filter((c) => c.totalBytes / whole >= MIN_SHARE).map((c) => c.id)
		);
		expect(document.querySelector('[data-map-static]')).toBeNull();
		// The list says the same, small ones included.
		for (const child of inside.children)
			expect(document.querySelector(`li[data-item-id="${child.id}"]`)).toBeTruthy();
	});

	it('puts the keyboard on the biggest rectangle of the folder it went down into', async () => {
		const api = await mockApi();
		const report = await api.storageReport();
		await show(api);
		cell(report.folders[0].id).focus();
		cell(report.folders[0].id).click();
		await wait(100);
		expect(document.activeElement).toBe(cells()[0]);
		expect(document.activeElement?.closest('[data-map]')).toBeTruthy();
	});

	it('draws a file as a link that opens it in the explorer, and a folder as a button', async () => {
		const response = await inFolder([
			item('file', 600 * MB, false),
			item('folder', 400 * MB, true)
		]);
		expect(cell('file').tagName).toBe('A');
		expect(cell('file').getAttribute('href')).toContain('open=file');
		expect(cell('file').getAttribute('aria-label')).toBe(
			m.stp_map_file({
				name: 'item-file',
				size: size(600 * MB),
				share: percentOf(600 * MB, response.folder.totalBytes)
			})
		);
		expect(cell('folder').tagName).toBe('BUTTON');
		expect(cell('folder').getAttribute('aria-label')).toBe(
			m.stp_map_folder({
				name: 'item-folder',
				size: size(400 * MB),
				share: percentOf(400 * MB, response.folder.totalBytes)
			})
		);
	});

	it('goes back up by the breadcrumb, and the map is the top level again', async () => {
		const api = await mockApi();
		const report = await api.storageReport();
		await show(api);
		const top = cells().map((c) => c.dataset.mapId);
		cell(report.folders[0].id).click();
		await wait(100);
		expect(cells().map((c) => c.dataset.mapId)).not.toEqual(top);
		document
			.querySelector<HTMLElement>(`nav[aria-label="${m.stp_crumb_label()}"] button`)!
			.click();
		await wait(100);
		expect(cells().map((c) => c.dataset.mapId)).toEqual(top);
		expect(document.querySelector('[data-map-static]')).toBeTruthy();
	});
});

describe('sizes that are zero or tiny', () => {
	it('draws no rectangle for an empty item or dust, and leaves them to the list', async () => {
		await inFolder([item('a', 1_000_000), item('empty', 0), item('dust', 10)]);
		expect(cells().map((c) => c.dataset.mapId)).toEqual(['a']);
		for (const id of ['a', 'empty', 'dust'])
			expect(document.querySelector(`li[data-item-id="${id}"]`)).toBeTruthy();
		expect(document.body.textContent).toContain(m.stp_map_small());
	});

	it('says nothing about small items when none was left out', async () => {
		await inFolder(EIGHT);
		expect(document.body.textContent).not.toContain(m.stp_map_small());
	});

	it('draws no map for a folder that holds nothing', async () => {
		await inFolder([]);
		expect(document.querySelector('[data-map]')).toBeNull();
		expect(document.body.textContent).toContain(m.stp_folder_empty());
	});
});
