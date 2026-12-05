import {
	MeshError,
	eachLine,
	finish,
	floats,
	num,
	words,
	zUpToYUp,
	type Mesh,
	type MeshLimits
} from './mesh.ts';

// The blanks of the server (internal/model3d/stl.go) before "solid", in any case.
const SOLID = /^[ \t\r\n\v\f]*solid/i;

/**
 * Reads an STL, binary or text, as the server does: binary when the size is
 * 84 + 50 n with n the count at byte 80, otherwise text when it starts with
 * "solid", otherwise corrupt. The normals of the file are ignored.
 */
export function readSTL(bytes: Uint8Array, limits: MeshLimits): Mesh {
	if (bytes.length >= 84) {
		const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
		const n = view.getUint32(80, true);
		if (bytes.length === 84 + 50 * n) return readBinary(view, n, limits);
	}
	const head = new TextDecoder('latin1').decode(bytes.subarray(0, 512));
	if (SOLID.test(head)) return readText(bytes, limits);
	throw new MeshError('corrupt');
}

function readBinary(view: DataView, n: number, limits: MeshLimits): Mesh {
	// Counted before anything is allocated.
	if (n > limits.maxTriangles) throw new MeshError('too_large');
	const positions = new Float32Array(n * 9);
	for (let t = 0; t < n; t++) {
		// 12 bytes of normal, then three vertices, then 2 bytes of attributes.
		const at = 84 + 50 * t + 12;
		for (let k = 0; k < 9; k++) positions[t * 9 + k] = view.getFloat32(at + 4 * k, true);
	}
	zUpToYUp(positions);
	const indices = new Uint32Array(n * 3);
	for (let i = 0; i < indices.length; i++) indices[i] = i;
	return finish(positions, indices, 0);
}

function readText(bytes: Uint8Array, limits: MeshLimits): Mesh {
	const positions = floats();
	let inFacet = false;
	let corners = 0;
	let triangles = 0;
	eachLine(bytes, (line) => {
		const w = words(line);
		switch ((w[0] ?? '').toLowerCase()) {
			case 'facet':
				if (inFacet) throw new MeshError('corrupt');
				inFacet = true;
				corners = 0;
				break;
			case 'vertex':
				if (!inFacet || corners === 3 || w.length < 4) throw new MeshError('corrupt');
				positions.push(num(w[1]));
				positions.push(num(w[2]));
				positions.push(num(w[3]));
				corners++;
				break;
			case 'endfacet':
				if (!inFacet || corners !== 3) throw new MeshError('corrupt');
				inFacet = false;
				if (++triangles > limits.maxTriangles) throw new MeshError('too_large');
				break;
		}
	});
	if (inFacet) throw new MeshError('corrupt');
	const out = positions.done();
	zUpToYUp(out);
	const indices = new Uint32Array(triangles * 3);
	for (let i = 0; i < indices.length; i++) indices[i] = i;
	return finish(out, indices, 0);
}
