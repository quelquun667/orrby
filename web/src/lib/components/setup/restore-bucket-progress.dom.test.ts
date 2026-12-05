import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import { formatBytes } from '#lib/i18n/format.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';
import { JOB_POLL_MS } from '#lib/serverbackup/restore.ts';
import type { RestoreState } from '#lib/serverbackup/types.ts';
import RestoreFlow from './RestoreFlow.svelte';

/*
 * The bar of a download from a bucket, in the restore at setup, with fake
 * clocks: the page asks the server how far it is as soon as the download
 * runs, then every JOB_POLL_MS, and the percentage and the bytes follow the
 * answers. (A phone showed "0 %" for two captures 1.5 s apart: the first
 * question waited a full period.)
 */
const SIZE = 271 * 1024 * 1024;
const NAME = 'orrby-backup-20261205T030000Z.orrby';

function running(received: number): RestoreState {
	return {
		folder: { path: '/data/backups', archives: [] },
		upload: {
			id: 'u-bucket',
			size: SIZE,
			received,
			name: NAME,
			source: 's3',
			s3: {
				endpoint: 'https://s3.example.org',
				region: '',
				bucket: 'alex-copies',
				prefix: 'orrby-backups/',
				pathStyle: false
			}
		},
		download: { upload_id: 'u-bucket', state: 'running', error: null },
		job: null
	};
}

let instance: object | null = null;

async function tickFor(ms: number) {
	await vi.advanceTimersByTimeAsync(ms);
	flushSync();
}

const box = () => document.querySelector('[data-bucket-running]')!;
const bytes = (n: number) => formatBytes(n, getLocale());

function mountFlow() {
	instance = mount(RestoreFlow, {
		target: document.body,
		props: { run: (call) => call('ABCD-EFGH-JKLM'), onback: () => {}, onready: () => {} }
	});
}

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	sessionStorage.clear();
	document.body.innerHTML = '';
	vi.useRealTimers();
	vi.restoreAllMocks();
});

describe('the bar of a download from a bucket', () => {
	it('asks how far it is at once, not after a full period', async () => {
		vi.useFakeTimers();
		// The page loads at 0 bytes; the server had 46 Mio by the first question.
		const read = vi
			.spyOn(api.serverBackup, 'restoreState')
			.mockResolvedValueOnce(running(0))
			.mockResolvedValue(running(46 * 1024 * 1024));
		mountFlow();
		await tickFor(0);
		// Nothing of the period has passed: the page already shows the 46 Mio.
		expect(read.mock.calls.length).toBeGreaterThanOrEqual(2);
		expect(box().textContent).toContain(bytes(46 * 1024 * 1024));
		expect(box().querySelector('[role="progressbar"]')?.getAttribute('aria-valuenow')).toBe(
			'16'
		);
	});

	it('follows the bytes the server received, each period', async () => {
		vi.useFakeTimers();
		let received = 0;
		vi.spyOn(api.serverBackup, 'restoreState').mockImplementation(async () =>
			running(received)
		);
		mountFlow();
		await tickFor(0);
		expect(box().querySelector('[role="progressbar"]')?.getAttribute('aria-valuenow')).toBe(
			'0'
		);
		for (const [mib, percent] of [
			[68, '25'],
			[136, '50'],
			[271, '100']
		] as const) {
			received = mib * 1024 * 1024;
			await tickFor(JOB_POLL_MS);
			if (percent === '100') break;
			expect(box().querySelector('[role="progressbar"]')?.getAttribute('aria-valuenow')).toBe(
				percent
			);
			expect(box().textContent).toContain(`${bytes(received)} / ${bytes(SIZE)}`);
		}
		// Whole: the bar gives way to the "downloaded" line.
		expect(document.querySelector('[data-bucket-done]')).not.toBeNull();
	});

	it('keeps asking every period, no faster', async () => {
		vi.useFakeTimers();
		const read = vi.spyOn(api.serverBackup, 'restoreState').mockResolvedValue(running(1000));
		mountFlow();
		await tickFor(0);
		const first = read.mock.calls.length;
		await tickFor(JOB_POLL_MS * 3 + 10);
		// Three more questions in three periods: an answer does not restart the loop at once.
		expect(read.mock.calls.length - first).toBe(3);
	});

	it('says the download once to a screen reader: the growing bytes are not a live region', async () => {
		vi.useFakeTimers();
		let received = 0;
		vi.spyOn(api.serverBackup, 'restoreState').mockImplementation(async () =>
			running(received)
		);
		mountFlow();
		await tickFor(0);
		const live = () =>
			[...box().querySelectorAll('[role="status"], [role="alert"], [aria-live]')].map(
				(node) => node.textContent?.trim()
			);
		const before = live();
		expect(before).toEqual([`${m.restore_bucket_downloading({ name: NAME })}`]);
		received = 100 * 1024 * 1024;
		await tickFor(JOB_POLL_MS);
		expect(box().querySelector('[data-bucket-bytes]')?.textContent).toContain(bytes(received));
		expect(
			box().querySelector('[data-bucket-bytes]')?.closest('[role="status"], [aria-live]')
		).toBeNull();
		expect(live()).toEqual(before);
	});
});
