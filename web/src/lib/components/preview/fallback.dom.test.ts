import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import type { ThumbnailState } from '#lib/api/types.ts';
import type { FileEntry, FileKind } from '#lib/files/model.ts';
import Fallback from './Fallback.svelte';

/*
 * What the viewer shows of a file it cannot read: a video the browser cannot
 * play (MOV, MKV) shows its poster, in the biggest size, once the Video
 * previews addon made one; everything else shows the drawing, and asks for
 * nothing.
 */
let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
});

function entry(kind: FileKind, thumbnail: ThumbnailState, name = 'trip.mov'): FileEntry {
	return {
		id: 'n1',
		spaceId: 1,
		parentId: null,
		mime: kind === 'video' ? 'video/quicktime' : 'application/pdf',
		thumbnail,
		kind,
		name,
		bytes: 1000,
		format: 'MOV',
		modifiedAt: new Date(),
		createdAt: new Date()
	};
}

function render(file: FileEntry, failed = false) {
	mounted.push(mount(Fallback, { target: document.body, props: { entry: file, failed } }));
	flushSync();
	return document.querySelector<HTMLImageElement>('img[data-testid="fallback-thumbnail"]');
}

describe('Fallback poster', () => {
	it('shows the biggest poster of a video it cannot play', () => {
		const img = render(entry('video', 'ready'))!;
		expect(img.getAttribute('src')).toBe('/api/v1/nodes/n1/thumbnail?size=1024');
		expect(img.getAttribute('alt')).toBe('');
		img.dispatchEvent(new Event('load'));
		flushSync();
		expect(img.getAttribute('alt')).toBe('Preview of trip.mov');
		// The download stays.
		expect(document.querySelector('a[download]')).not.toBeNull();
	});

	it('also for a video that failed to load', () => {
		expect(render(entry('video', 'ready'), true)).not.toBeNull();
	});

	it('falls back to the drawing when the poster does not load', () => {
		const img = render(entry('video', 'ready'))!;
		img.dispatchEvent(new Event('error'));
		flushSync();
		expect(document.querySelector('img')).toBeNull();
		expect(document.querySelector('[aria-hidden="true"]')).not.toBeNull();
	});

	it.each(['pending', 'failed', 'none'] as const)('makes no request while it is %s', (state) => {
		expect(render(entry('video', state))).toBeNull();
		expect(document.querySelector('img')).toBeNull();
	});

	it('no request for a file of another kind', () => {
		expect(render(entry('pdf', 'ready', 'report.pdf'))).toBeNull();
	});
});
