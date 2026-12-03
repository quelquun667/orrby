import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import type { FileKind } from '#lib/files/model.ts';
import type { FileEntry } from '#lib/files/model.ts';
import type { ThumbnailState } from '#lib/api/types.ts';
import DetailsBody from './DetailsBody.svelte';

/*
 * The details block of a file: an image, or a video with a poster, whose
 * thumbnail is ready shows it, in the biggest size; everything else shows the
 * drawing, and asks for nothing.
 */
let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
});

function entry(kind: FileKind, thumbnail: ThumbnailState, name = 'beach.jpg'): FileEntry {
	return {
		id: 'n1',
		spaceId: 1,
		parentId: null,
		mime: kind === 'image' ? 'image/jpeg' : '',
		thumbnail,
		kind,
		name,
		bytes: 1000,
		format: 'JPG',
		modifiedAt: new Date(),
		createdAt: new Date()
	};
}

function render(file: FileEntry, sheet = false) {
	mounted.push(
		mount(DetailsBody, { target: document.body, props: { entry: file, headingId: 'h', sheet } })
	);
	flushSync();
	return document.querySelector<HTMLImageElement>('img[data-testid="details-thumbnail"]');
}

describe('DetailsBody thumbnail', () => {
	it('shows the biggest thumbnail of an image whose thumbnail is ready', () => {
		const img = render(entry('image', 'ready'))!;
		expect(img.getAttribute('src')).toBe('/api/v1/nodes/n1/thumbnail?size=1024');
	});

	it('also on the phone sheet', () => {
		expect(render(entry('image', 'ready'), true)).not.toBeNull();
	});

	it('gives the picture a useful text once it has loaded, and none before', () => {
		const img = render(entry('image', 'ready'))!;
		expect(img.getAttribute('alt')).toBe('');
		img.dispatchEvent(new Event('load'));
		flushSync();
		expect(img.getAttribute('alt')).toBe('Preview of beach.jpg');
	});

	it('falls back to the drawing when the thumbnail does not load', () => {
		const img = render(entry('image', 'ready'))!;
		img.dispatchEvent(new Event('error'));
		flushSync();
		expect(document.querySelector('img')).toBeNull();
		expect(document.querySelector('[aria-hidden="true"]')).not.toBeNull();
	});

	it.each(['pending', 'failed', 'none'] as const)('makes no request while it is %s', (state) => {
		expect(render(entry('image', state))).toBeNull();
		expect(document.querySelector('img')).toBeNull();
	});

	it.each(['pdf', 'folder', 'doc'] as const)('no thumbnail request for a %s', (kind) => {
		expect(render(entry(kind, 'ready'))).toBeNull();
	});

	// A video has a thumbnail once the Video previews addon made its poster.
	it('shows the poster of a video whose thumbnail is ready', () => {
		const img = render(entry('video', 'ready', 'trip.mp4'))!;
		expect(img.getAttribute('src')).toBe('/api/v1/nodes/n1/thumbnail?size=1024');
	});

	it.each(['pending', 'failed', 'none'] as const)(
		'no poster request for a video while it is %s',
		(state) => {
			expect(render(entry('video', state, 'trip.mp4'))).toBeNull();
		}
	);
});
