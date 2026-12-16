import {
	MeshError,
	eachLine,
	finish,
	floats,
	num,
	words,
	uints,
	type Mesh,
	type MeshLimits
} from './mesh.ts';
import { afterKeyword, type MaterialRange } from './mtl.ts';

/** More material changes than this and the colours are left out: a draw call each. */
const MAX_RANGES = 512;

/**
 * The index of a vertex in an "f" line ("7", "7/2", "7//3", "7/2/3"), from
 * 0, as the server reads it (internal/model3d/obj.go): a negative index
 * counts back from the vertices read so far, and one before the first is
 * corrupt; a positive one (a "+" allowed) may name a vertex defined further
 * down, and is checked against the total at the end of the file. Zero is
 * corrupt.
 */
function vertexIndex(word: string, count: number): number {
	const slash = word.indexOf('/');
	const text = slash === -1 ? word : word.slice(0, slash);
	if (!/^[+-]?\d+$/.test(text)) throw new MeshError('corrupt');
	const n = Number(text);
	if (n === 0) throw new MeshError('corrupt');
	const index = n < 0 ? count + n : n - 1;
	if (index < 0) throw new MeshError('corrupt');
	return index;
}

/**
 * Reads an OBJ as the server does: "v" and "f" lines; a polygon of n vertices
 * gives n - 2 triangles, as a fan. Texture coordinates, normals and groups are
 * ignored. The "mtllib" line (the first one) and the "usemtl" lines are kept,
 * for the colours of the `.mtl` (mtl.ts); the mesh itself does not depend on them.
 */
export function readOBJ(bytes: Uint8Array, limits: MeshLimits): Mesh {
	const positions = floats();
	const indices = uints();
	const maxVertices = 3 * limits.maxTriangles;
	let vertices = 0;
	let triangles = 0;
	let top = 0; // one past the largest index of a face, checked at the end
	let mtllib: string | null = null;
	const ranges: MaterialRange[] = [];
	let material: string | null = null;
	let from = 0;
	let tooMany = false;
	const close = () => {
		if (material === null || indices.length === from) return;
		if (ranges.length >= MAX_RANGES) tooMany = true;
		else ranges.push({ name: material, start: from, count: indices.length - from });
	};
	eachLine(bytes, (line) => {
		const w = words(line);
		if (w[0] === 'mtllib') {
			mtllib ??= afterKeyword(line, 'mtllib');
		} else if (w[0] === 'usemtl') {
			close();
			material = afterKeyword(line, 'usemtl');
			from = indices.length;
		} else if (w[0] === 'v') {
			if (w.length < 4) throw new MeshError('corrupt');
			if (++vertices > maxVertices) throw new MeshError('too_large');
			positions.push(num(w[1]));
			positions.push(num(w[2]));
			positions.push(num(w[3]));
		} else if (w[0] === 'f') {
			if (w.length < 4) throw new MeshError('corrupt');
			const corners = w.slice(1).map((word) => vertexIndex(word, vertices));
			for (const c of corners) top = Math.max(top, c + 1);
			triangles += corners.length - 2;
			if (triangles > limits.maxTriangles) throw new MeshError('too_large');
			for (let k = 1; k + 1 < corners.length; k++) {
				indices.push(corners[0]);
				indices.push(corners[k]);
				indices.push(corners[k + 1]);
			}
		}
	});
	if (top > vertices) throw new MeshError('corrupt');
	close();
	const mesh = finish(positions.done(), indices.done(), 0);
	// Triangles left out change the places of the ranges: no colours then.
	if (mesh.dropped > 0 || tooMany) return mesh;
	return { ...mesh, mtllib, materials: ranges };
}
