import { Inflate } from 'three/examples/jsm/libs/fflate.module.js';
import {
	MAX_LINE,
	MeshError,
	finish,
	floats,
	num,
	uints,
	words,
	zUpToYUp,
	type Grow,
	type Mesh,
	type MeshLimits
} from './mesh.ts';

/*
 * A 3MF is a zip. Nothing here trusts what the zip says about sizes: the
 * central directory is checked before it is read, every part is inflated in
 * small steps behind one counter for the whole file, and a part never gets a
 * buffer of the size it announces.
 */

/** A central directory bigger than this (16 MiB) is refused before it is read. */
export const MAX_DIRECTORY = 16 * 2 ** 20;
/** `_rels/.rels` is small; more than 1 MiB is not a 3MF. */
const MAX_RELS = 2 ** 20;
/** Compressed bytes given to the inflater at a time: at most about 16 MiB come out of one. */
const STEP = 16 * 1024;

const MODEL_REL = 'http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel';

interface Entry {
	name: string;
	method: number;
	flags: number;
	compressed: number;
	offset: number;
}

const u16 = (v: DataView, at: number) => v.getUint16(at, true);
const u32 = (v: DataView, at: number) => v.getUint32(at, true);
const u64 = (v: DataView, at: number) => Number(v.getBigUint64(at, true));

function inside(bytes: Uint8Array, at: number, length: number): void {
	if (!(at >= 0 && length >= 0 && at + length <= bytes.length)) throw new MeshError('corrupt');
}

/** The central directory of a zip, checked: where it is and how many entries it lists. */
export interface ZipDirectory {
	bytes: Uint8Array;
	view: DataView;
	start: number;
	size: number;
	entries: number;
}

/**
 * Reads the end of the central directory (zip64 included) as the server does
 * (internal/model3d/zip.go): one disk only, the directory before the end
 * record, and no more than `maxZipEntries` entries or 16 MiB, before anything
 * of it is read.
 */
export function zipDirectory(bytes: Uint8Array, limits: MeshLimits): ZipDirectory {
	const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
	if (bytes.length < 22) throw new MeshError('corrupt');
	let end = -1;
	for (let at = bytes.length - 22; at >= Math.max(0, bytes.length - 22 - 65535); at--) {
		// The record and its comment end inside the file.
		if (u32(view, at) === 0x06054b50 && at + 22 + u16(view, at + 20) <= bytes.length) {
			end = at;
			break;
		}
	}
	if (end < 0) throw new MeshError('corrupt');
	if (u16(view, end + 4) !== 0 || u16(view, end + 6) !== 0) throw new MeshError('corrupt');
	let entries = u16(view, end + 10);
	let size = u32(view, end + 12);
	let start = u32(view, end + 16);
	if (entries === 0xffff || size === 0xffffffff || start === 0xffffffff) {
		const locator = end - 20;
		inside(bytes, locator, 20);
		if (u32(view, locator) !== 0x07064b50) throw new MeshError('corrupt');
		const at = u64(view, locator + 8);
		if (!(at <= locator && locator - at >= 56)) throw new MeshError('corrupt');
		if (u32(view, at) !== 0x06064b50) throw new MeshError('corrupt');
		entries = u64(view, at + 32);
		size = u64(view, at + 40);
		start = u64(view, at + 48);
	}
	if (entries > limits.maxZipEntries || size > MAX_DIRECTORY) throw new MeshError('too_large');
	if (!(start <= end && end - start >= size)) throw new MeshError('corrupt');
	return { bytes, view, start, size, entries };
}

/**
 * The entry name of the directory, as the server finds it: the first whose
 * name is the same but for the case, the directory read only as far as that
 * entry; `undefined` when there is none.
 */
export function findEntry(dir: ZipDirectory, name: string): Entry | undefined {
	const { bytes, view } = dir;
	const want = name.replace(/^\//, '').toLowerCase();
	const decoder = new TextDecoder();
	const stop = dir.start + dir.size;
	const within = (at: number, length: number) => {
		if (at + length > stop) throw new MeshError('corrupt');
	};
	let at = dir.start;
	for (let i = 0; i < dir.entries; i++) {
		within(at, 46);
		if (u32(view, at) !== 0x02014b50) throw new MeshError('corrupt');
		const nameLength = u16(view, at + 28);
		const extraLength = u16(view, at + 30);
		const commentLength = u16(view, at + 32);
		within(at + 46, nameLength + extraLength + commentLength);
		const entryName = decoder.decode(bytes.subarray(at + 46, at + 46 + nameLength));
		const next = at + 46 + nameLength + extraLength + commentLength;
		if (entryName.toLowerCase() !== want) {
			at = next;
			continue;
		}
		let compressed = u32(view, at + 20);
		let offset = u32(view, at + 42);
		const big = u32(view, at + 24) === 0xffffffff;
		if (big || compressed === 0xffffffff || offset === 0xffffffff) {
			// The zip64 extra field holds the sizes and offset that did not fit, in this order.
			let extra = at + 46 + nameLength;
			const extraEnd = extra + extraLength;
			let found = false;
			while (extra + 4 <= extraEnd) {
				const id = u16(view, extra);
				const length = u16(view, extra + 2);
				if (extra + 4 + length > extraEnd) break;
				if (id === 0x0001) {
					let field = extra + 4;
					const value = () => {
						if (field + 8 > extra + 4 + length) throw new MeshError('corrupt');
						const v = u64(view, field);
						if (v > 2 ** 62) throw new MeshError('corrupt');
						field += 8;
						return v;
					};
					if (big) value();
					if (compressed === 0xffffffff) compressed = value();
					if (offset === 0xffffffff) offset = value();
					found = true;
					break;
				}
				extra += 4 + length;
			}
			if (!found) throw new MeshError('corrupt');
		}
		return {
			name: entryName,
			method: u16(view, at + 10),
			flags: u16(view, at + 8),
			compressed,
			offset
		};
	}
	return undefined;
}

/** Counts every byte inflated from the file, all parts together. */
class Counter {
	total = 0;
	constructor(private readonly max: number) {}
	add(n: number): void {
		this.total += n;
		if (this.total > this.max) throw new MeshError('too_large');
	}
}

/** Gives the bytes of an entry, in pieces, as they come out of the inflater. */
function inflateEntry(
	bytes: Uint8Array,
	entry: Entry,
	counter: Counter,
	partMax: number,
	piece: (data: Uint8Array) => void
): void {
	// A part protected by the Secure Content extension is encrypted: not read.
	if (entry.flags & 1) throw new MeshError('unsupported');
	const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
	inside(bytes, entry.offset, 30);
	if (u32(view, entry.offset) !== 0x04034b50) throw new MeshError('corrupt');
	const data = entry.offset + 30 + u16(view, entry.offset + 26) + u16(view, entry.offset + 28);
	inside(bytes, data, entry.compressed);
	const source = bytes.subarray(data, data + entry.compressed);
	let part = 0;
	const take = (chunk: Uint8Array) => {
		part += chunk.length;
		if (part > partMax) throw new MeshError('too_large');
		counter.add(chunk.length);
		if (chunk.length > 0) piece(chunk);
	};
	if (entry.method === 0) {
		for (let at = 0; at < source.length; at += STEP) take(source.subarray(at, at + STEP));
		return;
	}
	if (entry.method !== 8) throw new MeshError('unsupported');
	const inflater = new Inflate((chunk: Uint8Array) => take(chunk));
	try {
		for (let at = 0; at < source.length; at += STEP) {
			inflater.push(source.subarray(at, at + STEP), at + STEP >= source.length);
		}
		if (source.length === 0) inflater.push(new Uint8Array(0), true);
	} catch (error) {
		if (error instanceof MeshError) throw error;
		throw new MeshError('corrupt');
	}
}

/** A start or empty tag of an XML stream: its local name (no prefix) and attributes. */
export interface Tag {
	name: string;
	close: boolean;
	empty: boolean;
	attrs: Record<string, string>;
}

// The blanks of XML: space, tab, CR and LF (not U+00A0), as encoding/xml.
const ATTR = /([^ \t\r\n=]+)[ \t\r\n]*=[ \t\r\n]*(?:"([^"]*)"|'([^']*)')/g;
const NAME = /^[^ \t\r\n/>]+/;

function localName(name: string): string {
	const colon = name.indexOf(':');
	return colon === -1 ? name : name.slice(colon + 1);
}

/**
 * A minimal XML reader, fed in pieces: it gives the tags and skips text,
 * comments, processing instructions and declarations. It knows no entity
 * (nothing is expanded). As the server's (internal/model3d/threemf.go):
 * - a token (a tag, a comment, a run of text) longer than 64 KiB is corrupt,
 *   as a line of the other text formats; the server counts bytes, this
 *   counts the characters of the decoded text, the same for ASCII;
 * - the tokens are counted as encoding/xml gives them (a start or an end tag
 *   1, an empty tag 2, a run of text between two tags 1), and more than
 *   `maxTokens` is too large: a zip bomb of empty tags stops there.
 */
export class XmlStream {
	private carry = '';
	private textRun = 0;
	private tokens = 0;
	private readonly decoder = new TextDecoder();
	constructor(
		private readonly tag: (tag: Tag) => void,
		private readonly maxTokens = Infinity
	) {}

	private count(n: number): void {
		this.tokens += n;
		if (this.tokens > this.maxTokens) throw new MeshError('too_large');
	}

	/** Adds `n` characters to the run of text in progress. */
	private text(n: number): void {
		this.textRun += n;
		if (this.textRun > MAX_LINE) throw new MeshError('corrupt');
	}

	/** Ends the run of text in progress, a token when it is not empty. */
	private endText(): void {
		if (this.textRun > 0) this.count(1);
		this.textRun = 0;
	}

	push(bytes: Uint8Array, final = false): void {
		let text = this.carry + this.decoder.decode(bytes, { stream: !final });
		let at = 0;
		for (;;) {
			const open = text.indexOf('<', at);
			if (open === -1) {
				this.text(text.length - at);
				at = text.length;
				break;
			}
			this.text(open - at);
			this.endText();
			const end = this.tagEnd(text, open);
			if (end === -1) {
				at = open;
				break;
			}
			this.emit(text.slice(open, end + 1));
			at = end + 1;
		}
		text = text.slice(at);
		if (text.length > MAX_LINE) throw new MeshError('corrupt');
		this.carry = text;
		if (final) {
			if (this.carry !== '') throw new MeshError('corrupt');
			this.endText();
		}
	}

	/** Where the markup that starts at `open` ends ('>'), or -1 when it is not all here yet. */
	private tagEnd(text: string, open: number): number {
		if (text.startsWith('<!--', open)) {
			const end = text.indexOf('-->', open + 4);
			return end === -1 ? -1 : end + 2;
		}
		if (text.startsWith('<![CDATA[', open)) {
			const end = text.indexOf(']]>', open + 9);
			return end === -1 ? -1 : end + 2;
		}
		let quote = '';
		for (let i = open + 1; i < text.length; i++) {
			const c = text[i];
			if (quote) {
				if (c === quote) quote = '';
			} else if (c === '"' || c === "'") quote = c;
			else if (c === '>') return i;
		}
		return -1;
	}

	private emit(markup: string): void {
		if (markup.length > MAX_LINE) throw new MeshError('corrupt');
		if (markup.startsWith('<?') || markup.startsWith('<!')) {
			this.count(1);
			return;
		}
		const close = markup.startsWith('</');
		const empty = markup.endsWith('/>');
		this.count(empty ? 2 : 1);
		const body = markup.slice(close ? 2 : 1, empty ? -2 : -1);
		const name = NAME.exec(body)?.[0];
		if (!name) throw new MeshError('corrupt');
		const attrs: Record<string, string> = {};
		for (const m of body.slice(name.length).matchAll(ATTR)) {
			attrs[localName(m[1])] = m[2] ?? m[3];
		}
		this.tag({ name: localName(name), close, empty, attrs });
	}
}

/** Objects of a model part, and components and build items each twice that, as the server. */
const MAX_OBJECTS = 100_000;

/**
 * An object id or a vertex index: a decimal uint32, as the server's
 * strconv.ParseUint, given back in a single spelling ("01" is "1").
 */
function uint32(text: string | undefined): string {
	if (text === undefined || !/^\d+$/.test(text)) throw new MeshError('corrupt');
	const n = Number(text);
	if (n > 0xffffffff) throw new MeshError('corrupt');
	return String(n);
}

/** A 3MF transform: 3x3 rows then the translation (row vectors: p' = p M + t). */
type Matrix = Float64Array;
const IDENTITY: Matrix = Float64Array.of(1, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0);

function parseMatrix(text: string | undefined): Matrix {
	if (text === undefined || text === '') return IDENTITY;
	const parts = words(text);
	if (parts.length !== 12) throw new MeshError('corrupt');
	return Float64Array.from(parts, num);
}

/** `a` then `b`: p (A) (B). */
function compose(a: Matrix, b: Matrix): Matrix {
	const out = new Float64Array(12);
	for (let r = 0; r < 4; r++) {
		for (let c = 0; c < 3; c++) {
			let v = r === 3 ? b[9 + c] : 0;
			for (let k = 0; k < 3; k++) v += a[r * 3 + k] * b[k * 3 + c];
			out[r * 3 + c] = v;
		}
	}
	return out;
}

interface ModelObject {
	vertices: Grow<Float32Array>;
	triangles: Grow<Uint32Array>;
	components: { id: string; transform: Matrix }[];
}

/**
 * Reads the geometry of a 3MF as the server does: the build items, their
 * objects, meshes and components, with their transforms. Colours and
 * materials are not read; parts in other model files (the Production
 * extension) are left out and counted.
 */
export function read3MF(bytes: Uint8Array, limits: MeshLimits): Mesh {
	const dir = zipDirectory(bytes, limits);
	const counter = new Counter(limits.maxInflated);
	// As the server: _rels/.rels is required, its first 3D model
	// relationship names the part, and a key store (Secure Content) makes
	// the file unsupported.
	const rels = findEntry(dir, '_rels/.rels');
	if (!rels) throw new MeshError('corrupt');
	let target = '';
	let secure = false;
	const relsReader = new XmlStream((tag) => {
		if (tag.name !== 'Relationship' || tag.close) return;
		const type = tag.attrs.Type ?? '';
		if (type === MODEL_REL && target === '') target = tag.attrs.Target ?? '';
		else if (type.endsWith('/keystore')) secure = true;
	});
	inflateEntry(bytes, rels, counter, MAX_RELS, (piece) => relsReader.push(piece));
	relsReader.push(new Uint8Array(0), true);
	if (secure) throw new MeshError('unsupported');
	if (target === '') throw new MeshError('corrupt');
	const part = findEntry(dir, target);
	if (!part) throw new MeshError('corrupt');

	const objects = new Map<string, ModelObject>();
	const items: { id: string; transform: Matrix }[] = [];
	let current: ModelObject | null = null;
	let dropped = 0;
	let vertices = 0;
	let triangles = 0;
	let references = 0;
	const reader = new XmlStream(
		(tag) => {
			if (tag.name === 'object') {
				if (tag.close) current = null;
				else {
					const id = uint32(tag.attrs.id);
					if (objects.has(id)) throw new MeshError('corrupt');
					if (objects.size >= MAX_OBJECTS) throw new MeshError('too_large');
					current = { vertices: floats(), triangles: uints(), components: [] };
					objects.set(id, current);
					if (tag.empty) current = null;
				}
				return;
			}
			if (tag.close) return;
			if (tag.name === 'vertex') {
				if (!current) throw new MeshError('corrupt');
				const x = num(tag.attrs.x);
				const y = num(tag.attrs.y);
				const z = num(tag.attrs.z);
				if (++vertices > 3 * limits.maxTriangles) throw new MeshError('too_large');
				current.vertices.push(x);
				current.vertices.push(y);
				current.vertices.push(z);
			} else if (tag.name === 'triangle') {
				if (!current) throw new MeshError('corrupt');
				const corners = ['v1', 'v2', 'v3'].map((key) => Number(uint32(tag.attrs[key])));
				if (++triangles > limits.maxTriangles) throw new MeshError('too_large');
				for (const v of corners) current.triangles.push(v);
			} else if (tag.name === 'component' || tag.name === 'item') {
				if (tag.name === 'component' && !current) throw new MeshError('corrupt');
				if (tag.attrs.path !== undefined) {
					dropped++;
					return;
				}
				const ref = {
					id: uint32(tag.attrs.objectid),
					transform: parseMatrix(tag.attrs.transform)
				};
				if (++references > 2 * MAX_OBJECTS) throw new MeshError('too_large');
				if (tag.name === 'item') items.push(ref);
				else current!.components.push(ref);
			}
		},
		16 * limits.maxTriangles + 2 ** 20
	);
	inflateEntry(bytes, part, counter, limits.maxInflated, (piece) => reader.push(piece));
	reader.push(new Uint8Array(0), true);

	for (const object of objects.values()) {
		const count = object.vertices.length / 3;
		for (let i = 0; i < object.triangles.length; i++) {
			if (object.triangles.get(i) >= count) throw new MeshError('corrupt');
		}
	}

	// Triangles and vertices of every instance, counted before anything is copied. A
	// cycle of components never ends: it stops at the depth limit, as corrupt.
	const sizes = new Map<string, { t: number; v: number }>();
	const sizeOf = (id: string, depth: number): { t: number; v: number } => {
		if (depth > limits.maxDepth) throw new MeshError('corrupt');
		const known = sizes.get(id);
		if (known) return known;
		const object = objects.get(id);
		if (!object) throw new MeshError('corrupt');
		const size = { t: object.triangles.length / 3, v: object.vertices.length / 3 };
		for (const c of object.components) {
			const child = sizeOf(c.id, depth + 1);
			size.t += child.t;
			size.v += child.v;
			if (size.t > limits.maxTriangles || size.v > 3 * limits.maxTriangles) {
				throw new MeshError('too_large');
			}
		}
		sizes.set(id, size);
		return size;
	};
	let total = { t: 0, v: 0 };
	for (const item of items) {
		const size = sizeOf(item.id, 1);
		total = { t: total.t + size.t, v: total.v + size.v };
		if (total.t > limits.maxTriangles || total.v > 3 * limits.maxTriangles) {
			throw new MeshError('too_large');
		}
	}

	const positions = new Float32Array(total.v * 3);
	const indices = new Uint32Array(total.t * 3);
	let nextVertex = 0;
	let nextIndex = 0;
	const emit = (id: string, m: Matrix) => {
		const object = objects.get(id)!;
		const base = nextVertex;
		const v = object.vertices;
		for (let i = 0; i < v.length; i += 3) {
			const x = v.get(i);
			const y = v.get(i + 1);
			const z = v.get(i + 2);
			const at = nextVertex * 3;
			positions[at] = x * m[0] + y * m[3] + z * m[6] + m[9];
			positions[at + 1] = x * m[1] + y * m[4] + z * m[7] + m[10];
			positions[at + 2] = x * m[2] + y * m[5] + z * m[8] + m[11];
			nextVertex++;
		}
		for (let i = 0; i < object.triangles.length; i++) {
			indices[nextIndex++] = base + object.triangles.get(i);
		}
		for (const c of object.components) emit(c.id, compose(c.transform, m));
	};
	for (const item of items) emit(item.id, item.transform);
	zUpToYUp(positions);
	return finish(positions, indices, dropped);
}
