/*
 * Which 3D format a file is. Small and pure: the explorer's opening code
 * imports it (reader.ts), never the viewer itself.
 */

/** The formats the viewer reads; glTF is read by three's GLTFLoader, the rest by the worker. */
export type ModelFormat = 'stl' | 'obj' | '3mf' | 'gltf' | 'glb';

/** The types the server gives 3D files (1.5.0 and later). */
const FORMAT_BY_MIME: Record<string, ModelFormat> = {
	'model/stl': 'stl',
	'model/obj': 'obj',
	'model/3mf': '3mf',
	'model/gltf+json': 'gltf',
	'model/gltf-binary': 'glb'
};

const FORMAT_BY_EXTENSION: Record<string, ModelFormat> = {
	stl: 'stl',
	obj: 'obj',
	'3mf': '3mf',
	gltf: 'gltf',
	glb: 'glb'
};

/**
 * Types a 3D file had before the server knew 3D (1.4 and older), or that say
 * nothing: the extension decides. Any other type (a PNG named ".stl") wins.
 */
const LOOSE_MIMES = new Set([
	'',
	'application/octet-stream',
	'binary/octet-stream',
	'text/plain',
	'application/json',
	'application/zip',
	'application/x-zip-compressed'
]);

/** The 3D format of a file, from its type, else its extension when the type says nothing. */
export function modelFormat(name: string, mime: string): ModelFormat | null {
	const type = mime.split(';')[0].trim().toLowerCase();
	const byType = FORMAT_BY_MIME[type];
	if (byType) return byType;
	if (!LOOSE_MIMES.has(type)) return null;
	const dot = name.lastIndexOf('.');
	const ext = dot > 0 ? name.slice(dot + 1).toLowerCase() : '';
	return FORMAT_BY_EXTENSION[ext] ?? null;
}

/**
 * The triangles a binary STL of this size holds (84-byte header and count,
 * then 50 bytes a triangle); null when the size is not one of a binary STL.
 */
export function stlBinaryTriangles(size: number): number | null {
	if (size < 84 || (size - 84) % 50 !== 0) return null;
	return (size - 84) / 50;
}
