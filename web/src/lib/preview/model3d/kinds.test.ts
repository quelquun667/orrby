import { describe, expect, it } from 'vitest';
import { kindOf, formatOf } from '#lib/files/model.ts';
import { previewKindOf } from '#lib/sharing/public.ts';
import { readerFor, viewerReaderFor } from '../reader.ts';
import { DESKTOP_LIMITS, SMALL_LIMITS } from './limits.ts';

/* Where 3D files go: the viewer's reader, the icon, the page of a shared link. */
describe('3D files outside the viewer', () => {
	it('open the 3D reader, by type, or by extension for files stored before 1.5.0', () => {
		for (const mime of [
			'model/stl',
			'model/obj',
			'model/3mf',
			'model/gltf+json',
			'model/gltf-binary'
		]) {
			expect(readerFor('x.bin', mime), mime).toBe('model');
		}
		expect(readerFor('part.stl', 'text/plain; charset=utf-8')).toBe('model');
		expect(viewerReaderFor('part.obj', 'text/plain')).toBe('model');
		expect(readerFor('print.3mf', 'application/zip')).toBe('model');
		expect(readerFor('scene.gltf', 'application/json')).toBe('model');
		expect(readerFor('scene.glb', 'application/octet-stream')).toBe('model');
		// A type that is clearly something else wins over the name.
		expect(readerFor('photo.stl', 'image/png')).toBe('image');
		expect(readerFor('archive.zip', 'application/zip')).toBe('archive');
	});

	it('get the box icon and the type "3D model"', () => {
		expect(kindOf('part.STL', 'text/plain')).toBe('model');
		expect(kindOf('scene', 'model/gltf-binary')).toBe('model');
		expect(formatOf('scene.gltf')).toBe('glTF');
		expect(formatOf('print.3mf')).toBe('3MF');
	});

	it('are shown on a shared link within the device limits, else offered for download', () => {
		expect(previewKindOf('model/stl', 'a.stl', 1000)).toBe('model');
		expect(previewKindOf('text/plain', 'a.obj', 1000)).toBe('model');
		expect(previewKindOf('model/gltf-binary', 'a.glb', 201 * 2 ** 20, DESKTOP_LIMITS)).toBe(
			'none'
		);
		expect(previewKindOf('model/gltf-binary', 'a.glb', 65 * 2 ** 20, SMALL_LIMITS)).toBe(
			'none'
		);
		expect(previewKindOf('model/gltf-binary', 'a.glb', 65 * 2 ** 20, DESKTOP_LIMITS)).toBe(
			'model'
		);
	});
});
