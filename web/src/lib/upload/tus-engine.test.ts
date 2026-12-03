import { describe, expect, it } from 'vitest';
import type { PreviousUpload } from 'tus-js-client';
import { CHUNK_SIZE, UPLOAD_LIFETIME_MS, metadataOf, pickPreviousUpload } from './tus-engine.ts';

const NOW = Date.parse('2026-11-15T12:00:00Z');

function stored(metadata: Record<string, string>, ageMs: number): PreviousUpload {
	return {
		size: 10,
		metadata,
		creationTime: new Date(NOW - ageMs).toString(),
		uploadUrl: 'http://localhost/api/v1/upload/abc',
		parallelUploadUrls: null,
		urlStorageKey: `key-${ageMs}`
	};
}

const job = (type: string, parentId: string | null) => ({
	file: new File(['x'], 'a.txt', { type }),
	filename: 'a.txt',
	spaceId: 3,
	parentId
});

describe('tus settings', () => {
	it('sends 50 MiB chunks and expects the server to keep uploads for 24 hours', () => {
		expect(CHUNK_SIZE).toBe(50 * 1024 * 1024);
		expect(UPLOAD_LIFETIME_MS).toBe(24 * 3600 * 1000);
	});
});

describe('metadataOf', () => {
	it('names only the file and the visitor for a drop link, whose folder the link knows', () => {
		const drop = (uploaderName: string) => ({
			...job('text/plain', 'f1'),
			drop: { endpoint: '/api/v1/public/t/upload', uploaderName }
		});
		expect(metadataOf(drop('Alex'))).toEqual({
			filename: 'a.txt',
			filetype: 'text/plain',
			uploaderName: 'Alex'
		});
		expect(metadataOf(drop(''))).toEqual({ filename: 'a.txt', filetype: 'text/plain' });
	});

	it('names the space, the folder, the file and its type', () => {
		expect(metadataOf(job('text/plain', 'f1'))).toEqual({
			spaceId: '3',
			parentId: 'f1',
			filename: 'a.txt',
			filetype: 'text/plain'
		});
	});

	it('leaves out the folder at the space root and the type when unknown', () => {
		expect(metadataOf(job('', null))).toEqual({ spaceId: '3', filename: 'a.txt' });
	});
});

describe('pickPreviousUpload', () => {
	const expected = { spaceId: '3', parentId: 'f1', filename: 'a.txt' };

	it('continues an upload for the same destination', () => {
		const match = stored(expected, 1000);
		expect(pickPreviousUpload([match], expected, NOW)).toBe(match);
	});

	it('does not continue one aimed at another folder, space or name', () => {
		for (const other of [
			{ ...expected, parentId: 'f2' },
			{ ...expected, spaceId: '4' },
			{ ...expected, filename: 'b.txt' }
		]) {
			expect(pickPreviousUpload([stored(other, 1000)], expected, NOW)).toBeUndefined();
		}
	});

	it('does not continue one the server has expired', () => {
		expect(
			pickPreviousUpload([stored(expected, UPLOAD_LIFETIME_MS + 1)], expected, NOW)
		).toBeUndefined();
	});

	it('takes the newest of several', () => {
		const older = stored(expected, 5000);
		const newer = stored(expected, 1000);
		expect(pickPreviousUpload([older, newer], expected, NOW)).toBe(newer);
	});
});
