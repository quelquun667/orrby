import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '#lib/api/index.ts';
import * as m from '#lib/paraglide/messages.js';
import type { RestoreState, RestoreUpload } from '#lib/serverbackup/types.ts';
import RestoreFromBucket from './RestoreFromBucket.svelte';

const terminate = vi.hoisted(() => vi.fn(async () => null as { status: number } | null));
vi.mock('#lib/serverbackup/restore.ts', async (importOriginal) => {
	const original = await importOriginal<typeof import('#lib/serverbackup/restore.ts')>();
	return { ...original, terminateRestoreUpload: terminate };
});

/*
 * The third source of the restore at setup, mounted for real: a backup
 * copied to an S3 bucket. The list, the download (the keys leave the page as
 * soon as the call is made), the failed and stopped downloads (only the keys
 * are typed again), and the abandon.
 */
let instance: object | null = null;

async function settle() {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		flushSync();
		await new Promise((resolve) => setTimeout(resolve, 5));
	}
}

function type(id: string, value: string) {
	const input = document.getElementById(id) as HTMLInputElement;
	input.value = value;
	input.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

const NAME = 'orrby-backup-20261205T030000Z.orrby';
const SECOND = 'orrby-backup-20261204T030000Z.orrby';

const s3Upload = (extra: Partial<RestoreUpload> = {}): RestoreUpload => ({
	id: 'u-bucket',
	size: 1000,
	received: 400,
	name: NAME,
	source: 's3',
	s3: {
		endpoint: 'https://s3.example.org',
		region: '',
		bucket: 'alex-copies',
		prefix: 'orrby-backups/',
		pathStyle: false
	},
	...extra
});

function state(extra: Partial<RestoreState> = {}): RestoreState {
	return { folder: { path: '/data/backups', archives: [] }, upload: null, job: null, ...extra };
}

function mountBucket(
	info: RestoreState,
	handlers: {
		onstate?: (s: RestoreState) => void;
		onpick?: (u: { id: string; name: string } | null) => void;
	} = {}
) {
	const run = vi.fn(<T>(call: (code: string) => Promise<T>) => call('ABCD-EFGH-JKLM'));
	instance = mount(RestoreFromBucket, {
		target: document.body,
		props: {
			run: run as never,
			info,
			onstate: handlers.onstate ?? (() => {}),
			onpick: handlers.onpick ?? (() => {})
		}
	});
	flushSync();
	return run;
}

const root = () => document.querySelector('[data-restore-bucket]')!;

async function fillForm() {
	document.querySelector<HTMLButtonElement>('[data-bucket-open]')!.click();
	flushSync();
	type('restore-bucket-endpoint', 'https://s3.example.org');
	type('restore-bucket-bucket', 'alex-copies');
	type('restore-bucket-access-key', 'AKIA-READ');
	type('restore-bucket-secret-key', 'the-secret');
}

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
	terminate.mockClear();
});

describe('the list of the bucket', () => {
	it('starts closed, says what it is for, and opens on a click', () => {
		mountBucket(state());
		expect(root().querySelector('[data-bucket-form]')).toBeNull();
		expect(root().textContent).toContain(m.restore_bucket_text());
		document.querySelector<HTMLButtonElement>('[data-bucket-open]')!.click();
		flushSync();
		expect(root().querySelector('[data-bucket-form]')).not.toBeNull();
	});

	it('sends nothing when the form is empty, and says which fields', async () => {
		const list = vi.spyOn(api.serverBackup, 'restoreS3List');
		mountBucket(state());
		document.querySelector<HTMLButtonElement>('[data-bucket-open]')!.click();
		flushSync();
		root().querySelector<HTMLFormElement>('[data-bucket-form]')!.requestSubmit();
		await settle();
		expect(list).not.toHaveBeenCalled();
		for (const id of [
			'restore-bucket-endpoint',
			'restore-bucket-bucket',
			'restore-bucket-access-key',
			'restore-bucket-secret-key'
		]) {
			expect(document.getElementById(id)!.getAttribute('aria-invalid')).toBe('true');
		}
	});

	it('lists the backups, then the download button waits for a choice', async () => {
		const list = vi.spyOn(api.serverBackup, 'restoreS3List').mockResolvedValue({
			archives: [
				{ name: NAME, size: 1000, created_at: '2026-12-05T03:00:00Z' },
				{ name: SECOND, size: 900, created_at: '2026-12-04T03:00:00Z' }
			],
			truncated: false
		});
		mountBucket(state());
		await fillForm();
		root().querySelector<HTMLFormElement>('[data-bucket-form]')!.requestSubmit();
		await settle();
		expect(list).toHaveBeenCalledOnce();
		expect(list.mock.calls[0][0]).toBe('ABCD-EFGH-JKLM');
		expect(list.mock.calls[0][1].s3).toMatchObject({
			endpoint: 'https://s3.example.org',
			bucket: 'alex-copies',
			accessKey: 'AKIA-READ',
			secretKey: 'the-secret'
		});
		expect(root().querySelectorAll('[data-bucket-archive]').length).toBe(2);
		expect(root().querySelector<HTMLButtonElement>('[data-bucket-download]')!.disabled).toBe(
			true
		);
		root().querySelectorAll<HTMLInputElement>('[data-bucket-archive]')[1].click();
		flushSync();
		expect(root().querySelector<HTMLButtonElement>('[data-bucket-download]')!.disabled).toBe(
			false
		);
	});

	it('says in words that the bucket cannot be reached', async () => {
		vi.spyOn(api.serverBackup, 'restoreS3List').mockRejectedValue(
			new ApiError(502, 'restore_s3_unreachable', 'x', {
				details: { reason: 'access_denied' }
			})
		);
		mountBucket(state());
		await fillForm();
		root().querySelector<HTMLFormElement>('[data-bucket-form]')!.requestSubmit();
		await settle();
		expect(root().querySelector('[data-bucket-problem]')!.textContent?.trim()).not.toBe('');
		expect(root().querySelector('[data-bucket-archive]')).toBeNull();
	});

	it('forgets the list when the address changes after it', async () => {
		vi.spyOn(api.serverBackup, 'restoreS3List').mockResolvedValue({
			archives: [{ name: NAME, size: 1000, created_at: '2026-12-05T03:00:00Z' }],
			truncated: false
		});
		mountBucket(state());
		await fillForm();
		root().querySelector<HTMLFormElement>('[data-bucket-form]')!.requestSubmit();
		await settle();
		expect(root().querySelector('[data-bucket-archive]')).not.toBeNull();
		type('restore-bucket-bucket', 'another-bucket');
		expect(root().querySelector('[data-bucket-archive]')).toBeNull();
	});
});

describe('the download', () => {
	async function listAndPick(onstate: (s: RestoreState) => void) {
		vi.spyOn(api.serverBackup, 'restoreS3List').mockResolvedValue({
			archives: [{ name: NAME, size: 1000, created_at: '2026-12-05T03:00:00Z' }],
			truncated: false
		});
		mountBucket(state(), { onstate });
		await fillForm();
		root().querySelector<HTMLFormElement>('[data-bucket-form]')!.requestSubmit();
		await settle();
		root().querySelector<HTMLInputElement>('[data-bucket-archive]')!.click();
		flushSync();
	}

	it('empties the keys once the call has gone, and reads the state again', async () => {
		const onstate = vi.fn();
		const download = vi
			.spyOn(api.serverBackup, 'restoreS3Download')
			.mockResolvedValue({ upload: s3Upload() });
		const read = vi.spyOn(api.serverBackup, 'restoreState').mockResolvedValue(
			state({
				upload: s3Upload(),
				download: { upload_id: 'u-bucket', state: 'running', error: null }
			})
		);
		await listAndPick(onstate);
		root().querySelector<HTMLButtonElement>('[data-bucket-download]')!.click();
		await settle();
		expect(download).toHaveBeenCalledOnce();
		expect(download.mock.calls[0][1]).toMatchObject({
			name: NAME,
			s3: { accessKey: 'AKIA-READ', secretKey: 'the-secret' }
		});
		expect(read).toHaveBeenCalled();
		expect(onstate).toHaveBeenCalled();
		// The keys left the page: not in the form's values, not in the DOM.
		expect(document.body.innerHTML).not.toContain('AKIA-READ');
		expect(document.body.innerHTML).not.toContain('the-secret');
		for (const input of document.querySelectorAll<HTMLInputElement>('input')) {
			expect(input.value).not.toContain('AKIA-READ');
			expect(input.value).not.toContain('the-secret');
		}
	});

	it('empties the keys even when the state read after the call fails', async () => {
		vi.spyOn(api.serverBackup, 'restoreS3Download').mockResolvedValue({ upload: s3Upload() });
		vi.spyOn(api.serverBackup, 'restoreState').mockRejectedValue(
			new ApiError(0, 'network', 'x')
		);
		await listAndPick(() => {});
		const access = document.getElementById('restore-bucket-access-key') as HTMLInputElement;
		const secret = document.getElementById('restore-bucket-secret-key') as HTMLInputElement;
		root().querySelector<HTMLButtonElement>('[data-bucket-download]')!.click();
		await settle();
		expect(access.value).toBe('');
		expect(secret.value).toBe('');
	});

	it('shows the progress of a download that runs', async () => {
		const read = vi.spyOn(api.serverBackup, 'restoreState').mockResolvedValue(state());
		mountBucket(
			state({
				upload: s3Upload(),
				download: { upload_id: 'u-bucket', state: 'running', error: null }
			})
		);
		const box = root().querySelector('[data-bucket-running]')!;
		expect(box.textContent).toContain(NAME);
		expect(box.querySelector('[role="progressbar"]')?.getAttribute('aria-valuenow')).toBe('40');
		expect(root().querySelector('[data-bucket-form]')).toBeNull();
		// The first question leaves at once (the bar does not wait a period).
		expect(read).toHaveBeenCalledOnce();
	});

	it('tells the wizard when the archive is whole, and lets the person abandon it', async () => {
		const onpick = vi.fn();
		mountBucket(state({ upload: s3Upload({ received: 1000 }) }), { onpick });
		await settle();
		expect(root().querySelector('[data-bucket-done]')!.textContent).toContain(NAME);
		expect(onpick).toHaveBeenCalledWith({ id: 'u-bucket', name: NAME });
		vi.spyOn(api.serverBackup, 'restoreState').mockResolvedValue(state());
		root().querySelector<HTMLButtonElement>('[data-bucket-abandon]')!.click();
		await settle();
		expect(terminate).toHaveBeenCalledOnce();
		expect(onpick).toHaveBeenLastCalledWith(null);
	});

	it('keeps the upload when the server refuses to abandon it, and says why', async () => {
		terminate.mockResolvedValueOnce({ status: 409, code: 'restore_running' } as never);
		const onpick = vi.fn();
		mountBucket(state({ upload: s3Upload({ received: 1000 }) }), { onpick });
		await settle();
		onpick.mockClear();
		root().querySelector<HTMLButtonElement>('[data-bucket-abandon]')!.click();
		await settle();
		expect(onpick).not.toHaveBeenCalled();
		expect(root().querySelector('[data-bucket-done]')).not.toBeNull();
	});
});

describe('a download that stopped or failed: only the keys are typed again', () => {
	it('stopped (Orrby restarted): the bucket is shown as it was, the keys are empty', async () => {
		mountBucket(
			state({
				upload: s3Upload(),
				download: { upload_id: 'u-bucket', state: 'stopped', error: null }
			})
		);
		await settle();
		const form = root().querySelector('[data-bucket-resume]')!;
		expect(form).not.toBeNull();
		expect(root().querySelector('[data-bucket-failed]')).toBeNull();
		expect(root().querySelector('[data-bucket-where]')!.textContent).toContain('alex-copies');
		expect(root().querySelector('[data-bucket-where]')!.textContent).toContain(
			'orrby-backups/'
		);
		expect(
			(document.getElementById('restore-bucket-access-key') as HTMLInputElement).value
		).toBe('');
		expect(
			(document.getElementById('restore-bucket-secret-key') as HTMLInputElement).value
		).toBe('');
		// Nothing else to fill: no endpoint or bucket field.
		expect(document.getElementById('restore-bucket-endpoint')).toBeNull();
		expect(document.getElementById('restore-bucket-bucket')).toBeNull();
	});

	it('refuses to resume with no keys, then resumes the same download with them', async () => {
		const download = vi
			.spyOn(api.serverBackup, 'restoreS3Download')
			.mockResolvedValue({ upload: s3Upload() });
		vi.spyOn(api.serverBackup, 'restoreState').mockResolvedValue(
			state({
				upload: s3Upload({ received: 500 }),
				download: { upload_id: 'u-bucket', state: 'running', error: null }
			})
		);
		mountBucket(
			state({
				upload: s3Upload(),
				download: { upload_id: 'u-bucket', state: 'stopped', error: null }
			})
		);
		await settle();
		root().querySelector<HTMLFormElement>('[data-bucket-resume]')!.requestSubmit();
		await settle();
		expect(download).not.toHaveBeenCalled();
		expect(
			document.getElementById('restore-bucket-access-key')!.getAttribute('aria-invalid')
		).toBe('true');
		type('restore-bucket-access-key', 'AKIA-READ');
		type('restore-bucket-secret-key', 'the-secret');
		root().querySelector<HTMLFormElement>('[data-bucket-resume]')!.requestSubmit();
		await settle();
		expect(download).toHaveBeenCalledOnce();
		expect(download.mock.calls[0][1]).toMatchObject({
			name: NAME,
			s3: {
				endpoint: 'https://s3.example.org',
				bucket: 'alex-copies',
				prefix: 'orrby-backups/',
				accessKey: 'AKIA-READ',
				secretKey: 'the-secret'
			}
		});
		expect(document.body.innerHTML).not.toContain('the-secret');
	});

	it('failed: says why, in words, and offers to try again with the keys', async () => {
		mountBucket(
			state({
				upload: s3Upload(),
				download: {
					upload_id: 'u-bucket',
					state: 'failed',
					error: { code: 'restore_s3_unreachable', message: 'x' }
				}
			})
		);
		await settle();
		expect(root().querySelector('[data-bucket-resume]')).not.toBeNull();
		expect(
			root().querySelector('[data-bucket-failed="restore_s3_unreachable"]')
		).not.toBeNull();
		expect(root().textContent).toContain(m.restore_bucket_failed_title());
	});

	it('an archive that changed in the bucket is said, not retried silently', async () => {
		vi.spyOn(api.serverBackup, 'restoreS3Download').mockRejectedValue(
			new ApiError(409, 'restore_s3_changed', 'x')
		);
		vi.spyOn(api.serverBackup, 'restoreState').mockResolvedValue(
			state({
				upload: s3Upload(),
				download: { upload_id: 'u-bucket', state: 'stopped', error: null }
			})
		);
		mountBucket(
			state({
				upload: s3Upload(),
				download: { upload_id: 'u-bucket', state: 'stopped', error: null }
			})
		);
		await settle();
		type('restore-bucket-access-key', 'AKIA-READ');
		type('restore-bucket-secret-key', 'the-secret');
		root().querySelector<HTMLFormElement>('[data-bucket-resume]')!.requestSubmit();
		await settle();
		expect(root().querySelector('[data-bucket-problem]')!.textContent?.trim()).not.toBe('');
	});
});
