import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import type { ReceivedFile, ShareLink } from '#lib/api/types.ts';
import ReceivedFilesDialog from './ReceivedFilesDialog.svelte';
import SharedHost from './SharedPage.test-host.svelte';

/*
 * The owner's side of a drop link: the count and the last file on its line of
 * the Shared page, and the files received, a hundred at a time.
 */

const drop = (over: Partial<ShareLink> = {}): ShareLink => ({
	id: 7,
	kind: 'drop',
	state: 'active',
	item: {
		id: 'folder',
		spaceId: 1,
		parentId: null,
		name: 'Homework',
		isDir: true,
		size: 0,
		mime: ''
	},
	createdBy: { id: 1, username: 'alex' },
	createdAt: '2026-11-22T10:00:00Z',
	expiresAt: null,
	disabledAt: null,
	hasPassword: false,
	maxDownloads: null,
	downloads: 0,
	maxFiles: null,
	maxFileBytes: null,
	filesReceived: 3,
	lastReceivedAt: '2026-11-22T12:30:00Z',
	optionsLocked: false,
	...over
});

const received = (n: number, over: Partial<ReceivedFile> = {}): ReceivedFile => ({
	node: {
		id: `n${n}`,
		spaceId: 1,
		parentId: 'folder',
		name: `essay-${n}.pdf`,
		isDir: false,
		size: 1000,
		mime: 'application/pdf'
	},
	uploaderName: 'Sam',
	receivedAt: '2026-11-22T12:30:00Z',
	size: 1000,
	...over
});

let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
}

async function showDialog(link: ShareLink = drop()) {
	mounted.push(
		mount(ReceivedFilesDialog, { target: document.body, props: { link, open: true } })
	);
	await settle();
}

const rows = () => [...document.querySelectorAll('[data-testid="received-row"]')];
const button = (label: string) =>
	[...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === label);

describe('the Shared page', () => {
	it('shows the count and the last file of a drop link, and opens the files received', async () => {
		vi.spyOn(api, 'listLinks').mockResolvedValue({ links: [drop()], cursor: null });
		const list = vi.spyOn(api, 'linkReceived').mockResolvedValue({
			files: [received(1)],
			cursor: null
		});
		mounted.push(mount(SharedHost, { target: document.body }));
		await settle();
		expect(document.body.textContent).toContain('Files received: 3');
		expect(document.querySelector('[data-testid="last-received"]')?.textContent).toMatch(
			/^Last file: .*2026/
		);
		(
			document.querySelector(
				'[aria-label="See the files received through the link of Homework"]'
			) as HTMLButtonElement
		).click();
		await settle();
		expect(list).toHaveBeenCalledWith(7);
		expect(rows()).toHaveLength(1);
	});

	it('gives the focus back to the button that opened the list, through the lazy import', async () => {
		vi.spyOn(api, 'listLinks').mockResolvedValue({ links: [drop()], cursor: null });
		vi.spyOn(api, 'linkReceived').mockResolvedValue({ files: [received(1)], cursor: null });
		mounted.push(mount(SharedHost, { target: document.body }));
		await settle();
		const opener = document.querySelector(
			'[aria-label="See the files received through the link of Homework"]'
		) as HTMLButtonElement;
		opener.focus();
		opener.click();
		// The dialog's code is loaded by the first click: wait for it to be on the page.
		await vi.waitFor(() => expect(document.querySelector('[role="dialog"]')).not.toBeNull());
		await settle();
		const dialog = document.querySelector('[role="dialog"]')!;
		expect(dialog.contains(document.activeElement)).toBe(true);
		(document.activeElement ?? dialog).dispatchEvent(
			new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
		);
		await settle();
		expect(document.querySelector('[role="dialog"]')).toBeNull();
		expect(document.activeElement).toBe(opener);
	});

	it('offers nothing of the kind on a share link', async () => {
		vi.spyOn(api, 'listLinks').mockResolvedValue({
			links: [drop({ kind: 'share', filesReceived: 0, lastReceivedAt: null })],
			cursor: null
		});
		mounted.push(mount(SharedHost, { target: document.body }));
		await settle();
		expect(document.querySelector('[aria-label^="See the files received"]')).toBeNull();
		expect(document.querySelector('[data-testid="last-received"]')).toBeNull();
	});

	it('does not show a last file for a drop link that received nothing', async () => {
		vi.spyOn(api, 'listLinks').mockResolvedValue({
			links: [drop({ filesReceived: 0, lastReceivedAt: null })],
			cursor: null
		});
		mounted.push(mount(SharedHost, { target: document.body }));
		await settle();
		expect(document.querySelector('[data-testid="last-received"]')).toBeNull();
	});
});

describe('the files received', () => {
	it('lists the name, who sent it, the size and the date, with a link to the file in its folder', async () => {
		vi.spyOn(api, 'linkReceived').mockResolvedValue({
			files: [received(1), received(2, { uploaderName: null })],
			cursor: null
		});
		await showDialog();
		expect(rows()).toHaveLength(2);
		expect(rows()[0].textContent).toContain('essay-1.pdf');
		expect(rows()[0].textContent).toContain('From Sam');
		expect(rows()[0].textContent).toMatch(/1,000\sB/);
		expect(rows()[0].textContent).toContain('2026');
		expect(rows()[1].textContent).toContain('No name given');
		const open = rows()[0].querySelector('a')!;
		expect(open.getAttribute('aria-label')).toBe('Open essay-1.pdf in its folder');
		expect(open.getAttribute('href')).toMatch(/\/files\/.*\?open=n1$/);
	});

	it('shows a file deleted since as a line without a link', async () => {
		vi.spyOn(api, 'linkReceived').mockResolvedValue({
			files: [received(1, { node: null })],
			cursor: null
		});
		await showDialog();
		expect(rows()[0].textContent).toContain('Item unavailable');
		expect(rows()[0].querySelector('a')).toBeNull();
		expect(rows()[0].textContent).toContain('From Sam');
	});

	it('says so when nothing was received', async () => {
		vi.spyOn(api, 'linkReceived').mockResolvedValue({ files: [], cursor: null });
		await showDialog(drop({ filesReceived: 0, lastReceivedAt: null }));
		expect(document.body.textContent).toContain('No file received yet.');
	});

	it('shows more with the cursor of the page, and no more once the last one is in', async () => {
		const first = Array.from({ length: 100 }, (_, i) => received(i));
		const second = Array.from({ length: 30 }, (_, i) => received(100 + i));
		const list = vi
			.spyOn(api, 'linkReceived')
			.mockResolvedValueOnce({ files: first, cursor: 'c100' })
			.mockResolvedValueOnce({ files: second, cursor: null });
		await showDialog();
		expect(rows()).toHaveLength(100);
		button('Show more')!.click();
		await settle();
		expect(list).toHaveBeenLastCalledWith(7, 'c100');
		expect(rows()).toHaveLength(130);
		expect(button('Show more')).toBeUndefined();
	});

	it('keeps what is shown and says so when a next page fails', async () => {
		vi.spyOn(api, 'linkReceived')
			.mockResolvedValueOnce({ files: [received(1)], cursor: 'c1' })
			.mockRejectedValueOnce(new ApiError(500, 'internal', 'boom'));
		await showDialog();
		button('Show more')!.click();
		await settle();
		expect(rows()).toHaveLength(1);
		expect(document.querySelector('[role="alert"]')?.textContent).toContain(
			'The files could not be loaded.'
		);
		expect(button('Show more')).toBeDefined();
	});

	it('says in words when the files cannot be loaded, and loads them again on request', async () => {
		vi.spyOn(api, 'linkReceived')
			.mockRejectedValueOnce(new ApiError(500, 'internal', 'boom'))
			.mockResolvedValueOnce({ files: [received(1)], cursor: null });
		await showDialog();
		expect(document.querySelector('[role="alert"]')?.textContent).toContain(
			'The files could not be loaded.'
		);
		button('Retry')!.click();
		await settle();
		expect(rows()).toHaveLength(1);
	});
});
