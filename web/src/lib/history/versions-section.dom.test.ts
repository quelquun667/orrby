import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { FileEntry } from '#lib/files/model.ts';
import * as m from '#lib/paraglide/messages.js';
import type { FileVersion } from './contract.ts';
import VersionsSection from './VersionsSection.svelte';

/*
 * The "Versions" section of a file's details: date, size and author of each
 * content, Restore and Download for the ones that are still kept.
 */
const entry: FileEntry = {
	id: 'f1',
	spaceId: 1,
	parentId: null,
	mime: 'application/pdf',
	thumbnail: 'none',
	kind: 'pdf',
	name: 'report.pdf',
	bytes: 10,
	format: 'PDF',
	modifiedAt: new Date(0),
	createdAt: new Date(0)
};

// The ids are opaque strings: nothing here reads a number in them.
const version = (n: number, over: Partial<FileVersion> = {}): FileVersion => ({
	id: `v${n}-sealed`,
	at: 1_700_000_000 + n * 3600,
	until: null,
	size: 1024 * n,
	sha256: `sha${n}`,
	by: { id: 1, name: 'Alex' },
	current: false,
	available: true,
	...over
});

let mounted: object[] = [];
afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
});

async function settle() {
	for (let i = 0; i < 5; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

async function render(versions: FileVersion[], canRestore = true, floor = 0) {
	let list = versions;
	const restoreVersion = vi.fn(async (_id: string, versionId: string) => {
		list = list.map((v) => ({ ...v, current: v.id === versionId }));
		return { node: {} as never, at: 1_700_500_000 };
	});
	const api = {
		historyVersions: vi.fn(async () => ({ floor, versions: list })),
		restoreVersion,
		restoreToDate: vi.fn(),
		historyVersionUrl: (id: string, v: string, download?: boolean) =>
			`/dl/${id}/${v}/${download}`
	};
	mounted.push(
		mount(VersionsSection, { target: document.body, props: { entry, canRestore, api } })
	);
	await settle();
	return { api, restoreVersion };
}

const items = () => [...document.querySelectorAll<HTMLElement>('[data-testid="version"]')];

describe('the versions of a file', () => {
	const versions = [
		version(3, { current: true }),
		version(2, { by: null }),
		version(1, { available: false })
	];

	it('lists each version with its size and author, the current one first', async () => {
		await render(versions);
		const rows = items();
		expect(rows).toHaveLength(3);
		expect(rows[0].textContent).toContain(m.history_version_current());
		expect(rows[0].textContent).toContain(m.history_version_by({ name: 'Alex' }));
		expect(rows[1].textContent).not.toContain(m.history_version_by({ name: 'Alex' }));
	});

	it('tells two versions of the same minute apart by their seconds', async () => {
		const base = 1_700_000_000 - (1_700_000_000 % 60);
		await render([
			version(2, { at: base + 12, current: true }),
			version(1, { at: base + 40 }),
			version(3, { at: base - 7200 })
		]);
		const names = [...document.querySelectorAll('[data-testid="version"] button')].map(
			(b) => b.getAttribute('aria-label') ?? ''
		);
		const restoreLabels = names.filter((n) => n.length > 0);
		expect(new Set(restoreLabels).size).toBe(restoreLabels.length);
		expect(restoreLabels.join('|')).toMatch(/:\d\d:\d\d/);
	});

	it('scrolls inside a capped height, so a long list does not push the actions below the fold', async () => {
		await render(
			Array.from({ length: 8 }, (_, i) => ({
				id: `v${i}`,
				at: 1_700_000_000 - i * 3600,
				until: i === 0 ? null : 1_700_000_000 - (i - 1) * 3600,
				size: 100 + i,
				sha256: null,
				by: null,
				current: i === 0,
				available: true
			}))
		);
		const list = document.querySelector<HTMLElement>('[data-testid="versions-list"]')!;
		expect(items()).toHaveLength(8);
		expect(list.className).toMatch(/\bmax-h-\d+\b/);
		expect(list.className).toContain('overflow-y-auto');
	});

	it('greys an unavailable version and gives it neither Restore nor Download', async () => {
		await render(versions);
		const lost = items()[2];
		expect(lost.textContent).toContain(m.history_version_unavailable());
		expect(lost.className).toContain('opacity-60');
		expect(lost.querySelector('button, a')).toBeNull();
	});

	it('gives Restore and Download to an old version, nothing to the current one', async () => {
		await render(versions);
		expect(items()[0].querySelector('button, a')).toBeNull();
		const old = items()[1];
		expect(old.querySelectorAll('button')).toHaveLength(1);
		expect(old.querySelector('a')!.getAttribute('href')).toBe('/dl/f1/v2-sealed/true');
	});

	it('leaves Restore out for a reader, but keeps Download', async () => {
		await render(versions, false);
		const old = items()[1];
		expect(old.querySelector('button')).toBeNull();
		expect(old.querySelector('a')).not.toBeNull();
	});

	it('restores the version that was clicked and reads the list again', async () => {
		const { api, restoreVersion } = await render(versions);
		items()[1].querySelector('button')!.click();
		await settle();
		expect(restoreVersion).toHaveBeenCalledWith('f1', 'v2-sealed');
		expect(api.historyVersions).toHaveBeenCalledTimes(2);
		expect(items()[1].textContent).toContain(m.history_version_current());
	});

	it('lists and restores a version older than the floor, which the timeline does not reach', async () => {
		// After a stop and a resume of the history: the floor is newer than the oldest versions.
		const { restoreVersion } = await render(versions.slice(0, 2), true, 1_800_000_000);
		const old = items()[1];
		expect(old.textContent).not.toContain(m.history_version_unavailable());
		old.querySelector('button')!.click();
		await settle();
		expect(restoreVersion).toHaveBeenCalledWith('f1', 'v2-sealed');
	});

	it('says so when the versions cannot be loaded', async () => {
		const api = {
			historyVersions: async () => {
				throw new Error('down');
			},
			restoreVersion: vi.fn(),
			restoreToDate: vi.fn(),
			historyVersionUrl: () => ''
		};
		mounted.push(
			mount(VersionsSection, {
				target: document.body,
				props: { entry, canRestore: true, api: api as never }
			})
		);
		await settle();
		expect(document.querySelector('[role="alert"]')!.textContent).toBe(
			m.history_versions_error()
		);
	});
});
