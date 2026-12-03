import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import type { ArchiveListing } from '#lib/api/types.ts';
import { explorer } from '#lib/files/explorer.svelte.ts';
import type { FileEntry } from '#lib/files/model.ts';
import ArchiveView from './ArchiveView.svelte';

/*
 * The archive reader: the tree of what an archive holds, as the server lists
 * it, with the notices for a cut listing and encrypted entries, and the
 * cards for what cannot be listed.
 */
const entry = {
	id: 'z1',
	name: 'Photos.zip',
	kind: 'archive',
	format: 'ZIP',
	mime: 'application/zip'
} as unknown as FileEntry;

const at = '2025-03-01T10:00:00Z';

function listing(extra: Partial<ArchiveListing> = {}): ArchiveListing {
	return {
		format: 'zip',
		entries: [
			{ name: 'Photos 2025', size: 0, isDir: true, modifiedAt: at, encrypted: false },
			{
				name: 'Photos 2025/IMG_0001.jpg',
				size: 4096,
				isDir: false,
				modifiedAt: at,
				encrypted: false
			},
			{
				name: 'Photos 2025/Janvier/IMG_0002.jpg',
				size: 2048,
				isDir: false,
				modifiedAt: null,
				encrypted: false
			},
			{ name: 'Privé/relevé.pdf', size: 1024, isDir: false, modifiedAt: at, encrypted: true },
			{
				name: 'facture\\u202efdp.exe',
				size: 10,
				isDir: false,
				modifiedAt: at,
				encrypted: false
			}
		],
		truncated: false,
		encrypted: true,
		...extra
	};
}

let mounted: object[] = [];

async function render(answer: Promise<ArchiveListing>) {
	vi.spyOn(explorer.api, 'listArchive').mockReturnValue(answer);
	mounted.push(mount(ArchiveView, { target: document.body, props: { entry } }));
	flushSync();
	await answer.catch(() => {});
	await Promise.resolve();
	flushSync();
}

const rows = () =>
	[...document.querySelectorAll('li')].map((li) => li.textContent?.replace(/\s+/g, ' ').trim());

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('ArchiveView', () => {
	it('shows the root, its folders with their totals, and opens a folder on demand', async () => {
		await render(Promise.resolve(listing()));
		expect(explorer.api.listArchive).toHaveBeenCalledWith('z1');
		const header = (document.querySelector('header')?.textContent ?? '').replace(/\s+/g, ' ');
		expect(header).toContain('ZIP');
		expect(header).toMatch(/4 files · 3 folders · 7 KB once extracted/);
		expect(rows()).toHaveLength(3);
		expect(rows()[0]).toMatch(/^Photos 2025 2 files 6 KB/);
		// The name stays the escaped text the server sent.
		expect(rows()[2]).toContain('facture\\u202efdp.exe');

		const folder = document.querySelector('button[aria-expanded]') as HTMLButtonElement;
		expect(folder.getAttribute('aria-expanded')).toBe('false');
		folder.click();
		flushSync();
		expect(folder.getAttribute('aria-expanded')).toBe('true');
		expect(rows()).toHaveLength(5);
		expect(rows()[1]).toMatch(/^Janvier 1 file/);
		expect(rows()[2]).toMatch(/^IMG_0001\.jpg 4 KB/);
	});

	it('says when entries are encrypted and when the listing is cut', async () => {
		await render(Promise.resolve(listing({ truncated: true })));
		expect(document.body.textContent).toContain('Only the first 5 entries are listed');
		expect(document.body.textContent).toContain('Some files are encrypted');
		const prive = [...document.querySelectorAll('button[aria-expanded]')].find((b) =>
			b.textContent?.includes('Privé')
		) as HTMLButtonElement;
		prive.click();
		flushSync();
		expect(document.querySelector('[aria-label="Encrypted"]')).not.toBeNull();
	});

	it('opens a lone top folder at once', async () => {
		await render(
			Promise.resolve(
				listing({
					entries: [
						{
							name: 'projet/a.go',
							size: 1,
							isDir: false,
							modifiedAt: null,
							encrypted: false
						},
						{
							name: 'projet/b.go',
							size: 1,
							isDir: false,
							modifiedAt: null,
							encrypted: false
						}
					],
					encrypted: false
				})
			)
		);
		expect(rows()).toHaveLength(3);
		expect(document.body.textContent).not.toContain('encrypted');
	});

	it('says an empty archive is empty', async () => {
		await render(Promise.resolve(listing({ entries: [], encrypted: false })));
		expect(document.body.textContent).toContain('This archive is empty.');
	});

	it('shows the card of a file without preview, of an index too large, or of a failure', async () => {
		await render(Promise.reject(new ApiError(415, 'archive_unsupported', 'no')));
		expect(document.body.textContent).toContain('Preview unavailable');
		document.body.innerHTML = '';

		await render(Promise.reject(new ApiError(413, 'archive_too_large', 'no')));
		expect(document.body.textContent).toContain('too many files to be listed');
		expect(document.querySelector('a[download]')).not.toBeNull();
		document.body.innerHTML = '';

		await render(Promise.reject(new ApiError(503, 'storage_unavailable', 'no')));
		expect(document.body.textContent).toContain('could not be loaded');
	});
});
