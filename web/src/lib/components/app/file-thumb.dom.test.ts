import { flushSync, mount, unmount } from 'svelte';
import { afterEach, describe, expect, it } from 'vitest';
import type { FileEntry, FileKind } from '#lib/files/model.ts';
import FileThumb from './FileThumb.svelte';

/*
 * A 3D thumbnail is a square drawn on the muted panel with its own margin: the
 * grid shows all of it (contain). Every other thumbnail fills its frame (cover).
 */
let mounted: object[] = [];

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
});

function entry(kind: FileKind): FileEntry {
	return {
		id: 'n1',
		spaceId: 1,
		parentId: null,
		mime: '',
		thumbnail: 'ready',
		kind,
		name: 'part',
		bytes: 1000,
		format: 'X',
		modifiedAt: new Date(),
		createdAt: new Date()
	};
}

function thumb(kind: FileKind) {
	mounted.push(mount(FileThumb, { target: document.body, props: { entry: entry(kind) } }));
	flushSync();
	return document.querySelector('img')!;
}

describe('FileThumb', () => {
	it('shows a 3D model whole on the muted panel', () => {
		const img = thumb('model');
		expect(img.classList.contains('object-contain')).toBe(true);
		expect(img.classList.contains('bg-muted')).toBe(true);
		expect(img.classList.contains('object-cover')).toBe(false);
	});

	it('keeps the crop of a photo', () => {
		const img = thumb('image');
		expect(img.classList.contains('object-cover')).toBe(true);
		expect(img.classList.contains('object-contain')).toBe(false);
	});
});
