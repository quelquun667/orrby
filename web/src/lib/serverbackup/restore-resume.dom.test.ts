import type { HttpRequest, HttpResponse, HttpStack } from 'tus-js-client';
import { describe, expect, it, vi } from 'vitest';
import type { RestoreUpload } from './types.ts';
import {
	CANCEL_RETRY_DELAYS_MS,
	resumeUrlFor,
	sessionUploadStore,
	startRestoreUpload,
	type KeptUploadStore,
	type RestoreUploadHandle,
	type UploadFailure
} from './restore.ts';

// The browser build of tus-js-client, the one the page ships (its Node build reads no File).
vi.mock(
	'tus-js-client',
	async () =>
		// @ts-expect-error the browser build has no declaration file of its own (the package's types are the same API)
		await import('tus-js-client/lib.esm/browser/index.js')
);

/*
 * The upload of an archive at setup, continued after a restart of Orrby
 * (1.4). The real tus-js-client talks to a small tus 1.0 server in memory
 * that checks `X-Setup-Code` like Orrby's: when it "restarts" in the middle
 * of a PATCH, it keeps what it received and takes a new code. tus-js-client
 * then sends HEAD with the old code, gets 403, forgets the address and tries
 * a POST (403 too). The same file chosen again with the new code must
 * continue the same upload from where it stopped, not send it all again.
 */

const ENDPOINT = 'http://orrby.test/api/v1/setup/restore/upload/';

interface Stored {
	size: number;
	bytes: Uint8Array;
	offset: number;
}

class FakeServer implements HttpStack {
	code = 'AAAA-AAAA-AAAA';
	uploads = new Map<string, Stored>();
	posts = 0;
	refused = 0;
	/** The bytes each PATCH carried, in order. */
	patches: number[] = [];
	/** Stops in the middle of the next PATCH after this many bytes of the upload, and takes a new code. */
	cutAt: number | null = null;
	nextCode = 'BBBB-BBBB-BBBB';
	/** The DELETEs received, with the code and the tus version they carried. */
	deletes: { id: string; code: string; tus: string }[] = [];
	/** Refusals of the next DELETEs, in order: a 409 body of the contract each. */
	deleteRefusals: string[] = [];

	getName() {
		return 'fake';
	}

	createRequest(method: string, url: string): HttpRequest {
		const headers: Record<string, string> = {};
		return {
			getMethod: () => method,
			getURL: () => url,
			setHeader: (name, value) => void (headers[name.toLowerCase()] = value),
			getHeader: (name) => headers[name.toLowerCase()],
			setProgressHandler: () => {},
			send: (body) => this.answer(method, url, headers, body),
			abort: async () => {},
			getUnderlyingObject: () => null
		};
	}

	private async answer(
		method: string,
		url: string,
		headers: Record<string, string>,
		body: unknown
	): Promise<HttpResponse> {
		if (headers['x-setup-code'] !== this.code) {
			this.refused++;
			return reply(403, {}, JSON.stringify({ error: { code: 'setup_code_invalid' } }));
		}
		const id = url.slice(ENDPOINT.length);
		if (method === 'POST' && id === '') {
			this.posts++;
			const size = Number(headers['upload-length']);
			const newId = `u${this.posts}`;
			this.uploads.set(newId, { size, bytes: new Uint8Array(size), offset: 0 });
			return reply(201, { Location: `/api/v1/setup/restore/upload/${newId}` });
		}
		if (method === 'DELETE') {
			this.deletes.push({ id, code: headers['x-setup-code'], tus: headers['tus-resumable'] });
			const refusal = this.deleteRefusals.shift();
			if (refusal) return reply(409, {}, JSON.stringify({ error: { code: refusal } }));
			return this.uploads.delete(id) ? reply(204, {}) : reply(404, {});
		}
		const stored = this.uploads.get(id);
		if (!stored) return reply(404, {});
		if (method === 'HEAD') {
			return reply(200, {
				'Upload-Offset': String(stored.offset),
				'Upload-Length': String(stored.size)
			});
		}
		if (method === 'PATCH') {
			if (Number(headers['upload-offset']) !== stored.offset) return reply(409, {});
			const chunk = new Uint8Array(await (body as Blob).arrayBuffer());
			this.patches.push(chunk.length);
			if (this.cutAt !== null && stored.offset + chunk.length > this.cutAt) {
				const kept = this.cutAt - stored.offset;
				stored.bytes.set(chunk.subarray(0, kept), stored.offset);
				stored.offset += kept;
				this.cutAt = null;
				this.code = this.nextCode;
				throw new Error('the connection was cut');
			}
			stored.bytes.set(chunk, stored.offset);
			stored.offset += chunk.length;
			return reply(204, { 'Upload-Offset': String(stored.offset) });
		}
		return reply(405, {});
	}
}

function reply(status: number, headers: Record<string, string>, body = ''): HttpResponse {
	const lower = Object.fromEntries(Object.entries(headers).map(([k, v]) => [k.toLowerCase(), v]));
	return {
		getStatus: () => status,
		getHeader: (name) => lower[name.toLowerCase()],
		getBody: () => body,
		getUnderlyingObject: () => null
	};
}

const SIZE = 1000;
function archive(): File {
	const bytes = new Uint8Array(SIZE).map((_, i) => (i * 7) % 251);
	return new File([bytes], 'orrby-backup-20261204T232331Z.orrby', {
		lastModified: 1_700_000_000
	});
}

/** One run of the upload until it ends: the id when done, the failure otherwise. */
function run(
	file: File,
	server: FakeServer,
	code: () => string,
	store: KeptUploadStore,
	serverUploads: RestoreUpload[] = []
): Promise<{ done: string } | { failed: UploadFailure }> {
	return new Promise((resolve) => {
		startRestoreUpload(
			file,
			{ endpoint: ENDPOINT, code, store, serverUploads, httpStack: server },
			{
				onProgress: () => {},
				onDone: (id) => resolve({ done: id }),
				onError: (failed) => resolve({ failed })
			}
		).start();
	});
}

/**
 * An upload cut at 400 bytes by a restart of Orrby: stopped on the refused
 * code, its handle kept. The new code is typed afterwards: the handle's
 * next requests carry it.
 */
async function interrupted(server: FakeServer, store: KeptUploadStore) {
	server.cutAt = 400;
	let typed = server.code;
	const code = () => typed;
	let handle: RestoreUploadHandle | null = null;
	const ended = new Promise<UploadFailure>((resolve) => {
		handle = startRestoreUpload(
			archive(),
			{ endpoint: ENDPOINT, code, store, httpStack: server },
			{ onProgress: () => {}, onDone: () => {}, onError: resolve }
		);
		handle.start();
	});
	expect(await ended).toEqual({ status: 403, code: 'setup_code_invalid' });
	typed = server.code;
	return handle!;
}

function memoryStore(): KeptUploadStore {
	sessionStorage.clear();
	return sessionUploadStore();
}

describe('the upload of an archive after a restart of Orrby', () => {
	it('continues the same upload with the new code, from where the server stopped', async () => {
		const server = new FakeServer();
		server.cutAt = 400;
		const store = memoryStore();
		let typed = server.code;
		const file = archive();

		// The server restarts at 400 bytes with a new code: the upload stops on the refused code.
		const first = await run(file, server, () => typed, store);
		expect(first).toEqual({ failed: { status: 403, code: 'setup_code_invalid' } });
		expect(server.posts).toBe(1);
		expect(server.uploads.get('u1')?.offset).toBe(400);
		const refusedBefore = server.refused;
		expect(refusedBefore).toBe(2); // HEAD, then POST: never tried again by itself

		// The person types the new code and picks the same file again.
		typed = server.code;
		server.patches = [];
		const second = await run(file, server, () => typed, store);
		expect(second).toEqual({ done: 'u1' });
		expect(server.posts).toBe(1);
		expect(server.patches).toEqual([SIZE - 400]);
		expect(server.uploads.get('u1')?.bytes).toEqual(new Uint8Array(await file.arrayBuffer()));
		expect(server.refused).toBe(refusedBefore);
		expect(store.get()).toBeNull();
	});

	it('sends the new code on its own retry when it is already known (read before each request)', async () => {
		const server = new FakeServer();
		server.cutAt = 300;
		const store = memoryStore();
		const file = archive();
		// The code is read from the server's current one: as if the new code was typed during the cut.
		const result = await run(file, server, () => server.code, store);
		expect(result).toEqual({ done: 'u1' });
		expect(server.posts).toBe(1);
		expect(server.refused).toBe(0);
		expect(server.patches).toEqual([SIZE, SIZE - 300]);
	});

	it('continues the upload the server reports when this tab kept nothing (another tab, a reload without storage)', async () => {
		const server = new FakeServer();
		server.cutAt = 600;
		const file = archive();
		await run(file, server, () => 'AAAA-AAAA-AAAA', memoryStore());
		server.patches = [];
		const result = await run(file, server, () => server.code, memoryStore(), [
			{ id: 'u1', size: SIZE, received: 600, name: file.name }
		]);
		expect(result).toEqual({ done: 'u1' });
		expect(server.posts).toBe(1);
		expect(server.patches).toEqual([SIZE - 600]);
	});

	it('starts a new upload when the upload the server reports has another size', async () => {
		const server = new FakeServer();
		server.cutAt = 600;
		const file = archive();
		await run(file, server, () => 'AAAA-AAAA-AAAA', memoryStore());
		const result = await run(file, server, () => server.code, memoryStore(), [
			{ id: 'u1', size: SIZE + 1, received: 600, name: file.name }
		]);
		expect(result).toEqual({ done: 'u2' });
		expect(server.posts).toBe(2);
		expect(server.uploads.get('u1')?.offset).toBe(600);
	});

	it('starts a new upload for another file of the same size than the upload the server reports', async () => {
		const server = new FakeServer();
		server.cutAt = 600;
		await run(archive(), server, () => 'AAAA-AAAA-AAAA', memoryStore());
		const other = new File([new Uint8Array(SIZE).fill(9)], 'other.orrby', { lastModified: 5 });
		server.patches = [];
		const result = await run(other, server, () => server.code, memoryStore(), [
			{ id: 'u1', size: SIZE, received: 600, name: archive().name }
		]);
		expect(result).toEqual({ done: 'u2' });
		expect(server.posts).toBe(2);
		expect(server.patches).toEqual([SIZE]);
		expect(server.uploads.get('u2')?.bytes).toEqual(new Uint8Array(SIZE).fill(9));
	});

	it('never continues an upload the server holds without a name', () => {
		const file = archive();
		const nameless = [{ id: 'u1', size: SIZE, received: 600, name: '' }];
		expect(resumeUrlFor(file, null, nameless, ENDPOINT)).toBeNull();
		expect(
			resumeUrlFor(
				file,
				null,
				[...nameless, { ...nameless[0], id: 'u2', name: file.name }],
				ENDPOINT
			)
		).toBe(`${ENDPOINT}u2`);
	});

	it('starts a new upload for a file of the same name and size but another date, when this tab kept one', async () => {
		const server = new FakeServer();
		server.cutAt = 500;
		const store = memoryStore();
		await run(archive(), server, () => 'AAAA-AAAA-AAAA', store);
		const kept = JSON.parse(sessionStorage.getItem('orrby.restore.upload') ?? 'null');
		expect(kept).toMatchObject({ url: expect.stringContaining('/u1'), size: SIZE });
		const later = new File([new Uint8Array(SIZE)], archive().name, {
			lastModified: 1_700_000_001
		});
		const result = await run(later, server, () => server.code, sessionUploadStore());
		expect(result).toEqual({ done: 'u2' });
		expect(server.posts).toBe(2);
	});

	it('starts a new upload for another file, even when one is kept', async () => {
		const server = new FakeServer();
		server.cutAt = 500;
		const store = memoryStore();
		await run(archive(), server, () => 'AAAA-AAAA-AAAA', store);
		const other = new File([new Uint8Array(SIZE)], 'other.orrby', { lastModified: 5 });
		const result = await run(other, server, () => server.code, store);
		expect(result).toEqual({ done: 'u2' });
		expect(server.posts).toBe(2);
	});
});

describe('giving up the upload of an archive', () => {
	it('deletes the upload on the server with the code of now, and forgets its address', async () => {
		const server = new FakeServer();
		const store = memoryStore();
		const handle = await interrupted(server, store);
		expect(server.uploads.has('u1')).toBe(true);
		expect(sessionStorage.getItem('orrby.restore.upload')).not.toBeNull();

		expect(await handle.cancel()).toBeNull();
		expect(server.deletes).toEqual([{ id: 'u1', code: 'BBBB-BBBB-BBBB', tus: '1.0.0' }]);
		expect(server.uploads.has('u1')).toBe(false);
		expect(store.get()).toBeNull();
		expect(sessionStorage.getItem('orrby.restore.upload')).toBeNull();

		// The same file chosen again starts from the beginning.
		server.patches = [];
		expect(await run(archive(), server, () => server.code, sessionUploadStore())).toEqual({
			done: 'u2'
		});
		expect(server.patches).toEqual([SIZE]);
	});

	it('tries again while a PATCH still writes (409 upload_busy), then deletes it', async () => {
		const server = new FakeServer();
		const store = memoryStore();
		const handle = await interrupted(server, store);
		server.deleteRefusals = ['upload_busy'];
		expect(await handle.cancel()).toBeNull();
		expect(server.deletes).toHaveLength(2);
		expect(server.uploads.has('u1')).toBe(false);
	});

	it('returns a refusal that lasts, keeps the upload and its address (409 upload_busy, then restore_running)', async () => {
		const server = new FakeServer();
		const store = memoryStore();
		const handle = await interrupted(server, store);
		server.deleteRefusals = ['upload_busy', 'upload_busy', 'upload_busy', 'upload_busy'];
		expect(await handle.cancel()).toEqual({ status: 409, code: 'upload_busy' });
		expect(server.deletes).toHaveLength(1 + CANCEL_RETRY_DELAYS_MS.length);
		expect(server.uploads.has('u1')).toBe(true);
		expect(store.get()?.url).toContain('/u1');

		// A restore under way is not tried again.
		server.deletes = [];
		server.deleteRefusals = ['restore_running'];
		expect(await handle.cancel()).toEqual({ status: 409, code: 'restore_running' });
		expect(server.deletes).toHaveLength(1);
		expect(store.get()?.url).toContain('/u1');
	}, 10_000);

	it('takes an upload the server no longer holds (404) as given up', async () => {
		const server = new FakeServer();
		const store = memoryStore();
		const handle = await interrupted(server, store);
		server.uploads.clear();
		expect(await handle.cancel()).toBeNull();
		expect(store.get()).toBeNull();
	});
});
