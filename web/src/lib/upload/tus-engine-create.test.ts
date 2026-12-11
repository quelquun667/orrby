import { describe, expect, it, vi } from 'vitest';

// A stand-in for tus.Upload: it records the options and keeps the URL the
// engine gives it.
type Options = {
	uploadDataDuringCreation?: boolean;
	onShouldRetry(error: unknown, attempt: number, options: unknown): boolean;
	onError(error: unknown): void;
};
const fake = vi.hoisted(() => ({ options: null as null | Options, url: null as string | null }));

vi.mock('tus-js-client', () => ({
	Upload: class {
		options: Options;
		constructor(_file: unknown, options: Options) {
			this.options = options;
			fake.options = options;
		}
		get url() {
			return fake.url;
		}
		set url(value: string | null) {
			fake.url = value;
		}
		findPreviousUploads = async () => [];
		resumeFromPreviousUpload() {}
		start() {}
		abort = async () => {};
	}
}));

const { createTusEngine, keptUploadUrl, DATA_IN_CREATION_MAX } = await import('./tus-engine.ts');

const events = {
	onProgress: () => {},
	onDone: () => {},
	onError: () => {},
	onRetrying: () => {}
};

function jobOf(size: number) {
	const file = { size, name: 'a.jpg', type: 'image/jpeg' } as unknown as File;
	return { file, filename: 'a.jpg', spaceId: 3, parentId: 'f1' };
}

/** A failed answer of the upload route, with or without a Location. */
const failed = (status: number, location?: string) => ({
	originalResponse: {
		getStatus: () => status,
		getBody: () => '',
		getHeader: (name: string) => (name === 'Location' ? location : undefined)
	}
});

describe('data in the creation request', () => {
	it('sends a small file in its creation, a big one after it', () => {
		createTusEngine().create(jobOf(300 * 1024), events);
		expect(fake.options?.uploadDataDuringCreation).toBe(true);
		createTusEngine().create(jobOf(DATA_IN_CREATION_MAX), events);
		expect(fake.options?.uploadDataDuringCreation).toBe(true);
		createTusEngine().create(jobOf(DATA_IN_CREATION_MAX + 1), events);
		expect(fake.options?.uploadDataDuringCreation).toBe(false);
	});

	it('takes the upload the server kept after a failed creation, instead of a second one', () => {
		fake.url = null;
		createTusEngine().create(jobOf(1000), events);
		const retry = fake.options?.onShouldRetry(failed(500, '/api/v1/upload/abc'), 0, {});
		expect(fake.url).toBe('http://localhost/api/v1/upload/abc');
		// Retrying now resumes that upload (HEAD), which finishes it.
		expect(retry).toBe(true);
	});

	it('keeps the URL it has', () => {
		fake.url = 'http://localhost/api/v1/upload/first';
		createTusEngine().create(jobOf(1000), events);
		fake.options?.onShouldRetry(failed(500, '/api/v1/upload/other'), 0, {});
		expect(fake.url).toBe('http://localhost/api/v1/upload/first');
	});
});

describe('keptUploadUrl', () => {
	it('resolves the Location against the endpoint', () => {
		const error = failed(503, '/api/v1/upload/abc') as unknown as Error;
		expect(keptUploadUrl(error, '/api/v1/upload/', 'https://files.example/explorer')).toBe(
			'https://files.example/api/v1/upload/abc'
		);
	});

	it('is null with no Location, or no answer', () => {
		expect(
			keptUploadUrl(failed(503) as unknown as Error, '/api/v1/upload/', 'http://h/')
		).toBeNull();
		expect(keptUploadUrl(new Error('offline'), '/api/v1/upload/', 'http://h/')).toBeNull();
	});
});
