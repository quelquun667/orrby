import type { HttpRequest, HttpResponse, HttpStack } from 'tus-js-client';
import { describe, expect, it, vi } from 'vitest';
import type { RestoreUpload } from './types.ts';
import {
	resumeUrlFor,
	sessionUploadStore,
	startRestoreUpload,
	type KeptUploadStore,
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
