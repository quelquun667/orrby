import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import RestoreFlow from './RestoreFlow.svelte';

/*
 * The restore at setup, the source stage: when the upload from this device
 * stops for good, the screen says why in words. The tus client is replaced by
 * one that fails as the real one does once its retries are spent (the real
 * delays add up to about a minute, and shouldRetry covers 409 and 5xx).
 */
type Events = { onError: (failure: { status: number; code?: string }) => void };
const started: { events: Events | null } = { events: null };

vi.mock('#lib/serverbackup/restore.ts', async (importOriginal) => {
	const original = await importOriginal<typeof import('#lib/serverbackup/restore.ts')>();
	return {
		...original,
		startRestoreUpload: (_file: File, _options: unknown, events: Events) => {
			started.events = events;
			return { start: () => {}, cancel: async () => {} };
		}
	};
});

let instance: object | null = null;

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

async function chooseFileThenFail(failure: { status: number; code?: string }) {
	vi.spyOn(api.serverBackup, 'restoreState').mockResolvedValue({
		folder: { path: '/data/backups', archives: [] },
		upload: null,
		job: null
	});
	vi.spyOn(api.serverBackup, 'restoreUploadEndpoint').mockReturnValue(
		'/api/v1/setup/restore/upload'
	);
	instance = mount(RestoreFlow, {
		target: document.body,
		props: {
			run: (call) => call('ABCD-EFGH-JKLM'),
			onback: () => {},
			onready: () => {}
		}
	});
	await settle();
	const input = document.querySelector<HTMLInputElement>('[data-restore-file]')!;
	const file = new File(['x'], 'server.orrby');
	Object.defineProperty(input, 'files', { value: [file], configurable: true });
	input.dispatchEvent(new Event('change', { bubbles: true }));
	await settle();
	expect(started.events).not.toBeNull();
	started.events!.onError(failure);
	await settle();
	return document.querySelector('[data-restore-upload-problem]')?.textContent?.trim();
}

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	started.events = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('Restore at setup: the upload from this device fails', () => {
	it('says another upload is still being written when the server stays busy (409 upload_busy)', async () => {
		const text = await chooseFileThenFail({ status: 409, code: 'upload_busy' });
		expect(text).toBe(m.restore_err_upload_busy());
		expect(text).not.toBe(m.restore_source_upload_failed());
	});

	it('says the upload did not finish for any other failure (500)', async () => {
		const text = await chooseFileThenFail({ status: 500, code: 'internal' });
		expect(text).toBe(m.restore_source_upload_failed());
		expect(text).not.toBe(m.restore_err_upload_busy());
	});
});
