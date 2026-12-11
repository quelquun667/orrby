import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { UPLOAD_NODE_HEADER } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { panelSummaryText } from '#lib/tasks/summary-text.ts';
import { createTusEngine, DATA_IN_CREATION_MAX } from './tus-engine.ts';
import { UploadQueueState } from './queue.svelte.ts';

/*
 * "Cancel all" with the real engine (tus-js-client) over a simulated
 * XMLHttpRequest: what the panel says of a file whose last bytes had arrived
 * when everything was stopped (issue #101). The engine is not told by a test
 * what to answer: it asks the server, as it does in the page.
 */

// The page gets the browser build of tus-js-client (XMLHttpRequest); in a test, Node would
// hand over its own build, which sends over its network stack. The same file the page runs.
vi.mock(
	'tus-js-client',
	// @ts-expect-error -- the browser build is plain JavaScript, with no declarations
	() => import('../../../node_modules/tus-js-client/lib.esm/browser/index.js')
);

const noTasks = { active: 0, done: 0, failed: 0, percent: 0 };

const BASE = 'http://localhost/api/v1/upload/';

interface Call {
	method: string;
	url: string;
	aborted: boolean;
	respond(status: number, headers?: Record<string, string>): void;
}

/** The requests the page made, and what to answer each one (nothing = it stays pending). */
const server = {
	calls: [] as Call[],
	answer: null as null | ((call: Call) => void)
};

class FakeXhr {
	status = 0;
	responseText = '';
	upload: { onprogress: ((event: unknown) => void) | null } = { onprogress: null };
	onload: (() => void) | null = null;
	onerror: ((error: unknown) => void) | null = null;
	#headers: Record<string, string> = {};
	#call: Call;

	constructor() {
		this.#call = {
			method: '',
			url: '',
			aborted: false,
			respond: (status, headers = {}) => {
				if (this.#call.aborted) return;
				this.status = status;
				this.#headers = headers;
				this.onload?.();
			}
		};
	}

	open(method: string, url: string) {
		this.#call.method = method;
		this.#call.url = url;
	}
	setRequestHeader() {}
	getResponseHeader(name: string) {
		return this.#headers[name] ?? null;
	}
	send() {
		server.calls.push(this.#call);
		server.answer?.(this.#call);
	}
	abort() {
		this.#call.aborted = true;
	}
}

const sent = (method: string) => server.calls.filter((call) => call.method === method);

async function settle(rounds = 12) {
	for (let i = 0; i < rounds; i++) await new Promise((resolve) => setTimeout(resolve, 0));
}

function queue() {
	return new UploadQueueState({
		engine: createTusEngine(),
		createFolder: async () => ({ id: 'f' })
	});
}

function file(size: number, name = 'a.bin') {
	return new File([new Uint8Array(size)], name);
}

beforeEach(() => {
	server.calls = [];
	server.answer = null;
	localStorage.clear();
	vi.stubGlobal('XMLHttpRequest', FakeXhr);
});

afterEach(() => {
	vi.unstubAllGlobals();
});

describe('a big file sending when everything is cancelled', () => {
	/** Creation answered, the PATCH left pending, and the server's answers to the ending. */
	function serve(afterwards: { delete: number; head: () => [number, Record<string, string>] }) {
		server.answer = (call) => {
			if (call.method === 'POST') {
				call.respond(201, { Location: `${BASE}u1`, 'Upload-Offset': '0' });
			} else if (call.method === 'DELETE') {
				call.respond(afterwards.delete);
			} else if (call.method === 'HEAD') {
				const [status, headers] = afterwards.head();
				call.respond(status, headers);
			}
		};
	}

	it('is a sent file when the server finished it before the end (the DELETE says 404, the HEAD says 200 with the node id)', async () => {
		const uploads = queue();
		serve({ delete: 404, head: () => [200, { [UPLOAD_NODE_HEADER]: 'node-1' }] });
		uploads.enqueue([{ file: file(DATA_IN_CREATION_MAX + 1), relativePath: 'a.bin' }], {
			spaceId: 1,
			parentId: null
		});
		await settle();
		expect(uploads.tasks[0].status).toBe('running');
		expect(sent('PATCH')).toHaveLength(1);

		await uploads.cancelAll();
		await settle();

		expect(sent('DELETE')).toHaveLength(1);
		expect(sent('HEAD')).toHaveLength(1);
		expect(uploads.tasks[0].status).toBe('done');
		expect(uploads.summary.done).toBe(1);
		// The line the panel ends on counts the file that arrived.
		expect(panelSummaryText(uploads.summary, 100, noTasks)).toBe(
			m.activity_summary_done({ count: 1 })
		);
	});

	it('is a cancelled file when the server forgot the upload (the HEAD says 404)', async () => {
		const uploads = queue();
		serve({ delete: 204, head: () => [404, {}] });
		uploads.enqueue([{ file: file(DATA_IN_CREATION_MAX + 1), relativePath: 'a.bin' }], {
			spaceId: 1,
			parentId: null
		});
		await settle();

		await uploads.cancelAll();
		await settle();

		expect(sent('DELETE')).toHaveLength(1);
		expect(sent('HEAD')).toHaveLength(1);
		expect(uploads.tasks[0].status).toBe('cancelled');
	});

	it('is cancelled too when the HEAD says the upload is not finished (no node id)', async () => {
		const uploads = queue();
		serve({ delete: 404, head: () => [200, {}] });
		uploads.enqueue([{ file: file(DATA_IN_CREATION_MAX + 1), relativePath: 'a.bin' }], {
			spaceId: 1,
			parentId: null
		});
		await settle();

		await uploads.cancelAll();
		await settle();

		expect(uploads.tasks[0].status).toBe('cancelled');
	});

	it('looks at no more than 5 uploads at a time (the DELETE and the HEAD of one go together)', async () => {
		const uploads = queue();
		let open = 0;
		let most = 0;
		server.answer = (call) => {
			if (call.method === 'POST') {
				call.respond(201, {
					Location: `${BASE}${server.calls.length}`,
					'Upload-Offset': '0'
				});
				return;
			}
			if (call.method === 'DELETE') {
				open++;
				most = Math.max(most, open);
				setTimeout(() => call.respond(204), 5);
			} else if (call.method === 'HEAD') {
				call.respond(404);
				open--;
			}
		};
		uploads.enqueue(
			Array.from({ length: 5 }, (_, i) => ({
				file: file(DATA_IN_CREATION_MAX + 1, `f${i}.bin`),
				relativePath: `f${i}.bin`
			})),
			{ spaceId: 1, parentId: null }
		);
		await settle();
		await uploads.cancelAll();
		await settle(30);
		expect(sent('DELETE')).toHaveLength(5);
		expect(sent('HEAD')).toHaveLength(5);
		expect(most).toBeLessThanOrEqual(5);
	});
});

describe('a small file whose creation carries the file when everything is cancelled', () => {
	const total = 100 * 1024;

	async function started() {
		const uploads = queue();
		uploads.enqueue([{ file: file(total), relativePath: 'a.bin' }], {
			spaceId: 1,
			parentId: null
		});
		await settle();
		const creation = sent('POST')[0];
		expect(creation).toBeDefined();
		return { uploads, creation };
	}

	it('is not cut: it finishes and the panel says it was sent', async () => {
		const { uploads, creation } = await started();
		await uploads.cancelAll();
		await settle();
		// Nothing was stopped, nothing was asked of the server, the page still waits.
		expect(creation.aborted).toBe(false);
		expect(sent('DELETE')).toHaveLength(0);
		expect(uploads.tasks[0].status).toBe('running');
		expect(uploads.hasActive).toBe(true);

		creation.respond(201, {
			Location: `${BASE}u9`,
			'Upload-Offset': String(total),
			[UPLOAD_NODE_HEADER]: 'node-9'
		});
		await settle();

		expect(uploads.tasks[0].status).toBe('done');
		expect(uploads.summary.done).toBe(1);
		// The line the panel ends on counts the file that arrived.
		expect(panelSummaryText(uploads.summary, 100, noTasks)).toBe(
			m.activity_summary_done({ count: 1 })
		);
		expect(uploads.hasActive).toBe(false);
	});

	it('is a cancelled file when it fails, and is not tried again', async () => {
		const { uploads, creation } = await started();
		await uploads.cancelAll();
		creation.respond(503);
		await settle(30);

		expect(uploads.tasks[0].status).toBe('cancelled');
		expect(sent('POST')).toHaveLength(1);
		expect(uploads.hasActive).toBe(false);
	});

	it('is cut by the cancel of its own row (only "Cancel all" leaves it to finish)', async () => {
		const { uploads, creation } = await started();
		uploads.cancel(uploads.tasks[0].id);
		await settle();
		expect(creation.aborted).toBe(true);
		expect(uploads.tasks[0].status).toBe('cancelled');
	});
});
