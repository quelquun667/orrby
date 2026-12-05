/*
 * What the readers of the 3D viewer share: the mesh they give, their errors
 * and their limits. The rules are the server's (internal/model3d): the same
 * file gets the same answer in the browser and in a thumbnail.
 */

export type { ModelFormat } from './format.ts';

/** The formats the worker reads. */
export type WorkerFormat = 'stl' | 'obj' | '3mf';

/** Why a model is not shown. */
export type MeshErrorCode = 'corrupt' | 'too_large' | 'unsupported';

export class MeshError extends Error {
	constructor(readonly code: MeshErrorCode) {
		super(`model3d: ${code}`);
		this.name = 'MeshError';
	}
}

/** Indexed geometry, already Y-up. */
export interface Mesh {
	positions: Float32Array;
	indices: Uint32Array;
	/** Triangles left out: a coordinate that is not finite, a part that is not followed. */
	dropped: number;
}

/** The limits of a read, the server's `model3d.Limits`. */
export interface MeshLimits {
	/** After every instance is expanded. */
	maxTriangles: number;
	/** 3MF: bytes decompressed in all, all parts together. */
	maxInflated: number;
	/** glTF: the JSON chunk, or the whole .gltf. */
	maxJSON: number;
	/** 3MF: entries of the central directory. */
	maxZipEntries: number;
	/** 3MF components, glTF nodes. */
	maxDepth: number;
}

export const DEFAULT_MESH_LIMITS: MeshLimits = {
	maxTriangles: 2_000_000,
	maxInflated: 2 ** 30,
	maxJSON: 64 * 2 ** 20,
	maxZipEntries: 10_000,
	maxDepth: 32
};

/** A line longer than this (64 KiB) is not text a 3D app writes. */
export const MAX_LINE = 64 * 1024;

/** A growable array of 32-bit floats or integers, doubled when full. */
export class Grow<T extends Float32Array | Uint32Array | Float64Array> {
	length = 0;
	constructor(
		private data: T,
		private readonly make: (n: number) => T
	) {}
	push(value: number): void {
		if (this.length === this.data.length) {
			const next = this.make(Math.max(16, this.data.length * 2));
			next.set(this.data);
			this.data = next;
		}
		this.data[this.length++] = value;
	}
	get(i: number): number {
		return this.data[i];
	}
	/** The values pushed, in an array of their exact length (a copy only when needed). */
	done(): T {
		return this.length === this.data.length
			? this.data
			: (this.data.slice(0, this.length) as T);
	}
}

export const floats = () => new Grow(new Float32Array(1024), (n) => new Float32Array(n));
export const uints = () => new Grow(new Uint32Array(1024), (n) => new Uint32Array(n));

/**
 * Leaves out the triangles that touch a vertex with a coordinate that is not
 * finite, and the vertices no triangle keeps, so nothing that is not a number
 * reaches the bounds or the graphics card. A mesh without a triangle left is
 * corrupt.
 */
export function finish(positions: Float32Array, indices: Uint32Array, dropped: number): Mesh {
	const vertices = positions.length / 3;
	let bad = false;
	for (let i = 0; i < positions.length; i++) {
		if (!Number.isFinite(positions[i])) {
			bad = true;
			break;
		}
	}
	if (!bad) {
		if (indices.length === 0) throw new MeshError('corrupt');
		return { positions, indices, dropped };
	}
	// -1: not kept yet; otherwise the new index of the vertex.
	const map = new Int32Array(vertices).fill(-1);
	const finite = (v: number) =>
		Number.isFinite(positions[3 * v]) &&
		Number.isFinite(positions[3 * v + 1]) &&
		Number.isFinite(positions[3 * v + 2]);
	const kept = uints();
	let next = 0;
	for (let t = 0; t < indices.length; t += 3) {
		const a = indices[t];
		const b = indices[t + 1];
		const c = indices[t + 2];
		if (!finite(a) || !finite(b) || !finite(c)) {
			dropped++;
			continue;
		}
		for (const v of [a, b, c]) {
			if (map[v] === -1) map[v] = next++;
			kept.push(map[v]);
		}
	}
	if (kept.length === 0) throw new MeshError('corrupt');
	const out = new Float32Array(next * 3);
	for (let v = 0; v < vertices; v++) {
		const at = map[v];
		if (at === -1) continue;
		out[3 * at] = positions[3 * v];
		out[3 * at + 1] = positions[3 * v + 1];
		out[3 * at + 2] = positions[3 * v + 2];
	}
	return { positions: out, indices: kept.done(), dropped };
}

/** Turns a Z-up model (STL, 3MF) Y-up in place: (x, y, z) becomes (x, z, -y). */
export function zUpToYUp(positions: Float32Array): void {
	for (let i = 0; i < positions.length; i += 3) {
		const y = positions[i + 1];
		positions[i + 1] = positions[i + 2];
		positions[i + 2] = -y;
	}
}

/**
 * Calls `line` with each line of `bytes`, as Latin-1 text (the numbers and
 * keywords of STL and OBJ are ASCII). A line longer than 64 KiB is corrupt.
 */
export function eachLine(bytes: Uint8Array, line: (text: string) => void): void {
	const decoder = new TextDecoder('latin1');
	let start = 0;
	while (start <= bytes.length) {
		let end = bytes.indexOf(10, start);
		if (end === -1) end = bytes.length;
		if (end - start > MAX_LINE) throw new MeshError('corrupt');
		if (end > start) line(decoder.decode(bytes.subarray(start, end)));
		start = end + 1;
	}
}

const SPECIAL = /^([+-]?)(nan|inf|infinity)$/i;
const DECIMAL = /^[+-]?(\d+\.?\d*|\.\d+)(e[+-]?\d+)?$/i;

/**
 * A number of a text format, as Go's strconv.ParseFloat reads it: "NaN" and
 * "Inf" are numbers (their triangles are dropped later); anything else that
 * is not a decimal number makes the file corrupt.
 */
export function num(text: string | undefined): number {
	if (text === undefined) throw new MeshError('corrupt');
	const special = SPECIAL.exec(text);
	if (special) {
		if (special[2].toLowerCase() === 'nan') return NaN;
		return special[1] === '-' ? -Infinity : Infinity;
	}
	if (!DECIMAL.test(text)) throw new MeshError('corrupt');
	return Number(text);
}
