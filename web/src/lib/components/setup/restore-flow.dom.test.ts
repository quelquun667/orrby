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
type Events = {
	onError: (failure: { status: number; code?: string }) => void;
	onDone: (id: string) => void;
	onProgress: (received: number, total: number) => void;
};
type Failure = { status: number; code?: string } | null;
const started: {
	events: Events | null;
	cancel: ReturnType<typeof vi.fn<() => Promise<Failure>>>;
	stop: ReturnType<typeof vi.fn<() => Promise<void>>>;
} = {
	events: null,
	cancel: vi.fn(async (): Promise<Failure> => null),
	stop: vi.fn(async () => {})
};

vi.mock('#lib/serverbackup/restore.ts', async (importOriginal) => {
	const original = await importOriginal<typeof import('#lib/serverbackup/restore.ts')>();
	return {
		...original,
		startRestoreUpload: (_file: File, _options: unknown, events: Events) => {
			started.events = events;
			return { start: () => {}, cancel: () => started.cancel(), stop: () => started.stop() };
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

const PARTIAL = { id: 'u1', size: 10, received: 4, name: 'server.orrby' };

/** The source stage, with `uploads` as the server reports them, and a file chosen. */
async function chooseFile(uploads: (typeof PARTIAL)[] = []) {
	const state = vi.spyOn(api.serverBackup, 'restoreState').mockResolvedValue({
		folder: { path: '/data/backups', archives: [] },
		uploads,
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
	return state;
}

async function chooseFileThenFail(failure: { status: number; code?: string }) {
	await chooseFile();
	started.events!.onError(failure);
	await settle();
	return document.querySelector('[data-restore-upload-problem]')?.textContent?.trim();
}

afterEach(() => {
	if (instance) void unmount(instance);
	instance = null;
	started.events = null;
	started.cancel = vi.fn(async (): Promise<Failure> => null);
	started.stop = vi.fn(async () => {});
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

describe('Restore at setup: the upload from this device, given up or left', () => {
	it('gives the upload up on the server, then reads the state again', async () => {
		const state = await chooseFile();
		const reads = state.mock.calls.length;
		document.querySelector<HTMLButtonElement>('[data-restore-cancel]')!.click();
		await settle();
		expect(started.cancel).toHaveBeenCalledOnce();
		expect(document.querySelector('[data-restore-uploading]')).toBeNull();
		expect(document.querySelector('[data-restore-upload-problem]')).toBeNull();
		expect(state.mock.calls.length).toBe(reads + 1);
	});

	it('says a refused give-up (409 upload_busy), keeps the panel, and tries again on a click', async () => {
		await chooseFile();
		started.cancel = vi.fn(async (): Promise<Failure> => ({
			status: 409,
			code: 'upload_busy'
		}));
		document.querySelector<HTMLButtonElement>('[data-restore-cancel]')!.click();
		await settle();
		const problem = document.querySelector('[data-restore-upload-problem]');
		expect(problem?.getAttribute('role')).toBe('alert');
		expect(problem?.textContent?.trim()).toBe(
			m.restore_source_upload_cancel_failed({ reason: m.restore_err_upload_busy() })
		);
		expect(document.querySelector('[data-restore-uploading]')).not.toBeNull();

		started.cancel = vi.fn(async (): Promise<Failure> => null);
		document.querySelector<HTMLButtonElement>('[data-restore-cancel]')!.click();
		await settle();
		expect(started.cancel).toHaveBeenCalledOnce();
		expect(document.querySelector('[data-restore-uploading]')).toBeNull();
		expect(document.querySelector('[data-restore-upload-problem]')).toBeNull();
	});

	it('says a give-up without an answer as a network trouble', async () => {
		await chooseFile();
		started.cancel = vi.fn(async (): Promise<Failure> => ({ status: 0, code: undefined }));
		document.querySelector<HTMLButtonElement>('[data-restore-cancel]')!.click();
		await settle();
		expect(document.querySelector('[data-restore-upload-problem]')?.textContent?.trim()).toBe(
			m.restore_source_upload_cancel_failed({ reason: m.err_network() })
		);
	});

	it('stops the upload without deleting it when the screen is left', async () => {
		await chooseFile();
		void unmount(instance!);
		instance = null;
		await settle();
		expect(started.stop).toHaveBeenCalledOnce();
		expect(started.cancel).not.toHaveBeenCalled();
	});

	it('drops the "interrupted" note once the file is sent', async () => {
		await chooseFile([PARTIAL]);
		started.events!.onError({ status: 500, code: 'internal' });
		await settle();
		expect(document.querySelector('[data-restore-resume]')).not.toBeNull();

		const input = document.querySelector<HTMLInputElement>('[data-restore-file]')!;
		Object.defineProperty(input, 'files', {
			value: [new File(['x'], 'server.orrby')],
			configurable: true
		});
		input.dispatchEvent(new Event('change', { bubbles: true }));
		await settle();
		started.events!.onDone('u1');
		await settle();
		expect(document.querySelector('[data-restore-uploaded]')).not.toBeNull();
		// The server's answer read before still says 4 of 10: the note must not come back.
		expect(document.querySelector('[data-restore-resume]')).toBeNull();
	});
});
