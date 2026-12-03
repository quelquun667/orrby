import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { PreviousUpload } from 'tus-js-client';
import type { Failure } from './failure.ts';

// A stand-in for tus.Upload: it records the options and lets the test fail it.
const fake = vi.hoisted(() => ({
	options: null as null | { onError(error: unknown): void },
	previous: [] as PreviousUpload[],
	removed: [] as string[]
}));

vi.mock('tus-js-client', () => ({
	Upload: class {
		options: { onError(error: unknown): void; urlStorage?: unknown };
		constructor(_file: unknown, options: { onError(error: unknown): void }) {
			this.options = {
				...options,
				urlStorage: { removeUpload: async (key: string) => void fake.removed.push(key) }
			};
			fake.options = this.options;
		}
		findPreviousUploads = async () => fake.previous;
		resumeFromPreviousUpload() {}
		start() {}
		abort = async () => {};
	}
}));

const { createTusEngine } = await import('./tus-engine.ts');

const job = {
	file: new File(['x'], 'a.txt', { type: 'text/plain' }),
	filename: 'a.txt',
	spaceId: 3,
	parentId: 'f1'
};
const answer = (status: number) => ({
	originalResponse: { getStatus: () => status, getBody: () => '', getHeader: () => undefined }
});

async function failWith(status: number, previous: PreviousUpload[]): Promise<Failure> {
	fake.previous = previous;
	let failure: Failure | undefined;
	const handle = createTusEngine().create(job, {
		onProgress() {},
		onDone() {},
		onError: (f) => (failure = f),
		onRetrying() {}
	});
	handle.start();
	await new Promise((resolve) => setTimeout(resolve, 0));
	fake.options?.onError(answer(status));
	return failure as Failure;
}

const stored: PreviousUpload = {
	size: 1,
	metadata: { spaceId: '3', parentId: 'f1', filename: 'a.txt', filetype: 'text/plain' },
	creationTime: new Date().toString(),
	uploadUrl: 'http://localhost/api/v1/upload/abc',
	parallelUploadUrls: null,
	urlStorageKey: 'key-1'
};

describe('tus engine, a 404', () => {
	beforeEach(() => {
		fake.removed = [];
	});

	it('is an expired upload when it continued a stored one, and the stored one is forgotten', async () => {
		expect((await failWith(404, [stored])).kind).toBe('expired');
		expect(fake.removed).toEqual(['key-1']);
	});

	it('is a missing folder when the upload was new, and nothing is forgotten', async () => {
		expect((await failWith(404, [])).kind).toBe('folder_gone');
		expect(fake.removed).toEqual([]);
	});
});
