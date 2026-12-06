import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '#lib/api/index.ts';
import type { RestoreState, RestoreUpload } from '#lib/serverbackup/types.ts';
import RestoreFlow from './RestoreFlow.svelte';

/*
 * The restore at setup, the source stage: an upload the server fills from a
 * bucket is never continued by a file chosen on this device, even one with
 * the same name and size (its bytes are the bucket's). The tus client is
 * replaced by one that only notes the address it was told to continue.
 */
const tusMade = vi.hoisted(() => [] as { uploadUrl: string | null }[]);

vi.mock('tus-js-client', () => ({
	Upload: class {
		url: string | null = null;
		constructor(_file: unknown, options: { uploadUrl: string | null }) {
			tusMade.push(options);
		}
		start() {}
		abort() {
			return Promise.resolve();
		}
	}
}));

let instance: object | null = null;

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

/** A partial upload of the server, of the file chosen below (same name, same size). */
function partial(source: 'file' | 's3'): RestoreUpload {
	return {
		id: 'u1',
		size: 1,
		received: 0,
		name: 'server.orrby',
		source,
		s3:
			source === 's3'
				? {
						endpoint: 'https://s3.example.org',
						region: '',
						bucket: 'alex-copies',
						prefix: 'orrby-backups/',
						pathStyle: false
					}
				: null
	};
}

/** The source stage with `upload` as the server reports it, then the same file chosen. */
async function chooseTheSameFile(upload: RestoreUpload): Promise<string | null> {
	const state: RestoreState = {
		folder: { path: '/data/backups', archives: [] },
		upload,
		download:
			upload.source === 's3' ? { upload_id: upload.id, state: 'stopped', error: null } : null,
		job: null
	};
	vi.spyOn(api.serverBackup, 'restoreState').mockResolvedValue(state);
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
	expect(tusMade).toHaveLength(1);
	return tusMade[0].uploadUrl;
}

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	tusMade.length = 0;
	sessionStorage.clear();
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

describe('Restore at setup: a file chosen next to a download from a bucket', () => {
	it('continues an upload sent from a file, of the same name and size', async () => {
		expect(await chooseTheSameFile(partial('file'))).toBe('/api/v1/setup/restore/upload/u1');
	});

	it('never continues the upload a bucket fills: the file starts a new upload', async () => {
		expect(await chooseTheSameFile(partial('s3'))).toBeNull();
	});
});
