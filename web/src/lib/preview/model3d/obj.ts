import {
	MeshError,
	eachLine,
	finish,
	floats,
	num,
	uints,
	type Mesh,
	type MeshLimits
} from './mesh.ts';

/**
 * The index of a vertex in an "f" line ("7", "7/2", "7//3", "7/2/3"), from
 * 0. A negative index counts back from the last vertex read; zero, or one
 * past the vertices read so far, is corrupt.
 */
function vertexIndex(word: string, count: number): number {
	const slash = word.indexOf('/');
	const text = slash === -1 ? word : word.slice(0, slash);
	if (!/^-?\d+$/.test(text)) throw new MeshError('corrupt');
	const n = Number(text);
	const index = n < 0 ? count + n : n - 1;
	if (n === 0 || index < 0 || index >= count) throw new MeshError('corrupt');
	return index;
}

/**
 * Reads an OBJ as the server does: "v" and "f" lines; a polygon of n vertices
 * gives n - 2 triangles, as a fan. Texture coordinates, normals, groups and
 * materials are ignored (the viewer shows OBJ in the neutral colour).
 */
export function readOBJ(bytes: Uint8Array, limits: MeshLimits): Mesh {
	const positions = floats();
	const indices = uints();
	const maxVertices = 3 * limits.maxTriangles;
	let vertices = 0;
	let triangles = 0;
	eachLine(bytes, (line) => {
		const words = line.trim().split(/\s+/);
		if (words[0] === 'v') {
			if (words.length < 4) throw new MeshError('corrupt');
			if (++vertices > maxVertices) throw new MeshError('too_large');
			positions.push(num(words[1]));
			positions.push(num(words[2]));
			positions.push(num(words[3]));
		} else if (words[0] === 'f') {
			if (words.length < 4) throw new MeshError('corrupt');
			const corners = words.slice(1).map((w) => vertexIndex(w, vertices));
			triangles += corners.length - 2;
			if (triangles > limits.maxTriangles) throw new MeshError('too_large');
			for (let k = 1; k + 1 < corners.length; k++) {
				indices.push(corners[0]);
				indices.push(corners[k]);
				indices.push(corners[k + 1]);
			}
		}
	});
	return finish(positions.done(), indices.done(), 0);
}
