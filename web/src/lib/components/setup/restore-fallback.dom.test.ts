import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import type { RestoreManifestResponse, RestoreRequest } from '#lib/serverbackup/types.ts';
import RestoreFlow from './RestoreFlow.svelte';

/*
 * The restore of an archive whose files were on S3 (1.10): when the bucket
 * does not answer (502 restore_storage_unreachable), the summary offers to
 * restore the files to this machine's disk. The click does not restore by
 * itself: the confirmation comes again, and the restore then carries
 * `storageFallback: "local"`.
 */
let instance: object | null = null;

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

const s3Archive: RestoreManifestResponse = {
	protection: 'none',
	manifest: {
		format: 1,
		protection: 'none',
		base_url: '',
		orrby_version: '1.9.0',
		schema: 41,
		created_at: '2026-12-10T03:00:00Z',
		storage: {
			kind: 's3',
			endpoint: 'https://s3.example.org',
			bucket: 'orrby-files',
			prefix: 'orrby/'
		},
		accounts: 2,
		spaces: 3,
		objects: 10,
		object_bytes: 1000,
		database_bytes: 100,
		mounts: [],
		components: []
	},
	mounts: [],
	will_migrate: false
};

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

const click = async (selector: string) => {
	document.querySelector<HTMLButtonElement>(selector)!.click();
	await settle();
};

describe('Restore: the bucket of the archive does not answer', () => {
	it('offers the local disk, asks again, then restores there', async () => {
		vi.spyOn(api.serverBackup, 'restoreState').mockResolvedValue({
			folder: {
				path: '/data/backups',
				archives: [{ name: 'a.orrby', size: 10, created_at: '2026-12-10T03:00:00Z' }]
			},
			upload: null,
			job: null
		});
		vi.spyOn(api.serverBackup, 'restoreManifest').mockResolvedValue(s3Archive);
		const started: RestoreRequest[] = [];
		vi.spyOn(api.serverBackup, 'restoreStart').mockImplementation(async (_c, request) => {
			started.push(request);
			if (started.length === 1) {
				throw new ApiError(
					502,
					'restore_storage_unreachable',
					'The bucket does not answer'
				);
			}
		});
		instance = mount(RestoreFlow, {
			target: document.body,
			props: { run: (call) => call('ABCD-EFGH-JKLM'), onback: () => {}, onready: () => {} }
		});
		await settle();
		document.querySelector<HTMLInputElement>('input[name="restore-source"]')!.click();
		flushSync();
		await click('[data-restore-continue]');
		expect(document.querySelector('[data-restore-fallback]')).toBeNull();

		await click('[data-restore-run]');
		await click('[data-restore-confirm-button]');
		expect(started).toHaveLength(1);
		expect(started[0]).not.toHaveProperty('storageFallback');
		expect(document.querySelector('[data-restore-problem]')?.textContent).toBeTruthy();
		expect(document.querySelector('[data-restore-fallback-box]')?.textContent).toContain(
			m.restore_fallback_text()
		);
		expect(document.querySelector('[data-restore-fallback]')?.textContent).toContain(
			m.restore_fallback_local()
		);

		// The click asks again: nothing is sent yet.
		await click('[data-restore-fallback]');
		expect(started).toHaveLength(1);
		expect(document.querySelector('[data-restore-problem]')).toBeNull();
		expect(document.querySelector('[data-restore-fallback-note]')?.textContent).toContain(
			m.restore_summary_storage_local()
		);

		await click('[data-restore-confirm-button]');
		expect(started).toHaveLength(2);
		expect(started[1].storageFallback).toBe('local');
		expect(document.getElementById('restore-title')?.textContent?.trim()).toBe(
			m.restore_running_title()
		);
	});
});
