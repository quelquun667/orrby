import { strToU8, zipSync } from 'three/examples/jsm/libs/fflate.module.js';

/*
 * Small 3D files written on the spot, for the tests and the demo API
 * (`npm run dev:mock`): a cube and a UV sphere in each format, and the
 * trapped files of the server's samples. Never part of the app's build.
 */

/** Z-up geometry, as an STL or a 3MF holds it. */
export interface Shape {
	vertices: number[][];
	triangles: number[][];
}

/** A cube of side `side`, centred on the origin: 12 triangles. */
export function cube(side = 2): Shape {
	const h = side / 2;
	const vertices = [
		[-h, -h, -h],
		[h, -h, -h],
		[h, h, -h],
		[-h, h, -h],
		[-h, -h, h],
		[h, -h, h],
		[h, h, h],
		[-h, h, h]
	];
	const quads = [
		[0, 3, 2, 1],
		[4, 5, 6, 7],
		[0, 1, 5, 4],
		[1, 2, 6, 5],
		[2, 3, 7, 6],
		[3, 0, 4, 7]
	];
	return {
		vertices,
		triangles: quads.flatMap(([a, b, c, d]) => [
			[a, b, c],
			[a, c, d]
		])
	};
}

/** A UV sphere of radius 1: 64 x 32 gives 3 968 triangles, as the server's sample. */
export function sphere(segments = 64, rings = 32): Shape {
	const vertices: number[][] = [[0, 0, 1]];
	for (let r = 1; r < rings; r++) {
		const theta = (Math.PI * r) / rings;
		for (let s = 0; s < segments; s++) {
			const phi = (2 * Math.PI * s) / segments;
			vertices.push([
				Math.sin(theta) * Math.cos(phi),
				Math.sin(theta) * Math.sin(phi),
				Math.cos(theta)
			]);
		}
	}
	vertices.push([0, 0, -1]);
	const bottom = vertices.length - 1;
	const at = (r: number, s: number) => 1 + (r - 1) * segments + (s % segments);
	const triangles: number[][] = [];
	for (let s = 0; s < segments; s++) triangles.push([0, at(1, s), at(1, s + 1)]);
	for (let r = 1; r < rings - 1; r++) {
		for (let s = 0; s < segments; s++) {
			triangles.push([at(r, s), at(r + 1, s), at(r + 1, s + 1)]);
			triangles.push([at(r, s), at(r + 1, s + 1), at(r, s + 1)]);
		}
	}
	for (let s = 0; s < segments; s++)
		triangles.push([bottom, at(rings - 1, s + 1), at(rings - 1, s)]);
	return { vertices, triangles };
}

/**
 * A coordinate as the text formats write it. Their grammar has no NaN nor
 * infinity: a value that is not finite is written 1e999, a decimal number
 * out of range, read as an infinity.
 */
function numText(v: number): string {
	return Number.isFinite(v) ? String(v) : v < 0 ? '-1e999' : '1e999';
}

export function stlText(shape: Shape, name = 'shape'): Uint8Array {
	const lines = [`solid ${name}`];
	for (const t of shape.triangles) {
		lines.push('  facet normal 0 0 0', '    outer loop');
		for (const v of t) lines.push(`      vertex ${shape.vertices[v].map(numText).join(' ')}`);
		lines.push('    endloop', '  endfacet');
	}
	lines.push(`endsolid ${name}`);
	return strToU8(lines.join('\n') + '\n');
}

/** A binary STL; `count` overrides the number written at byte 80 (a trap). */
export function stlBinary(shape: Shape, count?: number): Uint8Array {
	const n = shape.triangles.length;
	const bytes = new Uint8Array(84 + 50 * n);
	const view = new DataView(bytes.buffer);
	view.setUint32(80, count ?? n, true);
	shape.triangles.forEach((t, i) => {
		t.forEach((v, k) => {
			shape.vertices[v].forEach((c, j) =>
				view.setFloat32(84 + 50 * i + 12 + 12 * k + 4 * j, c, true)
			);
		});
	});
	return bytes;
}

/** An OBJ, Y-up as OBJ is: (x, y, z) of the shape is written (x, z, -y). */
export function objText(shape: Shape, faces?: string[]): Uint8Array {
	const lines = ['# test', 'o shape'];
	for (const [x, y, z] of shape.vertices)
		lines.push(`v ${numText(x)} ${numText(z)} ${numText(-y)}`);
	lines.push('vn 0 0 1', 'vt 0 0', 'usemtl none', 's off');
	for (const f of faces ?? shape.triangles.map((t) => t.map((v) => `${v + 1}//1`).join(' '))) {
		lines.push(`f ${f}`);
	}
	return strToU8(lines.join('\n') + '\n');
}

const RELS = `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Target="/3D/3dmodel.model" Id="rel0" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/></Relationships>`;

/** The 3D/3dmodel.model of a shape: one object, one build item. */
export function modelXml(shape: Shape, extra = '', items = '<item objectid="1"/>'): string {
	const vertices = shape.vertices
		.map(([x, y, z]) => `<vertex x="${numText(x)}" y="${numText(y)}" z="${numText(z)}"/>`)
		.join('');
	const triangles = shape.triangles
		.map(([a, b, c]) => `<triangle v1="${a}" v2="${b}" v3="${c}"/>`)
		.join('');
	return `<?xml version="1.0" encoding="UTF-8"?>
<model unit="millimeter" xml:lang="en-US" xmlns="http://schemas.microsoft.com/3dmanufacturing/core/2015/02">
<!-- a comment with > inside -->
<resources><object id="1" type="model"><mesh><vertices>${vertices}</vertices><triangles>${triangles}</triangles></mesh></object>${extra}</resources>
<build>${items}</build>
</model>`;
}

export function threeMf(model: string | Uint8Array, level: 0 | 6 | 9 = 6): Uint8Array {
	return zipSync(
		{
			'[Content_Types].xml': strToU8('<Types/>'),
			'_rels/.rels': strToU8(RELS),
			'3D/3dmodel.model': typeof model === 'string' ? strToU8(model) : model
		},
		{ level }
	);
}

/** Only the end of a central directory, that announces `entries` entries. */
export function zipEndAnnouncing(entries: number): Uint8Array {
	const bytes = new Uint8Array(22);
	const view = new DataView(bytes.buffer);
	view.setUint32(0, 0x06054b50, true);
	view.setUint16(8, 0xffff, true);
	view.setUint16(10, 0xffff, true);
	view.setUint32(12, 0, true);
	view.setUint32(16, 0, true);
	// 0xffff entries: the zip64 record holds the real number.
	const zip64 = new Uint8Array(56 + 20);
	const z = new DataView(zip64.buffer);
	z.setUint32(0, 0x06064b50, true);
	z.setBigUint64(24, BigInt(entries), true);
	z.setBigUint64(32, BigInt(entries), true);
	z.setBigUint64(40, 46n * BigInt(entries), true);
	z.setBigUint64(48, 0n, true);
	z.setUint32(56, 0x07064b50, true);
	z.setBigUint64(56 + 8, 0n, true);
	const out = new Uint8Array(zip64.length + bytes.length);
	out.set(zip64);
	out.set(bytes, zip64.length);
	return out;
}

type Json = Record<string, unknown>;

/** The JSON and binary chunk of a glTF of a shape (Y-up: (x, z, -y)). */
function gltfParts(
	shape: Shape,
	json: (doc: Json) => Json = (d) => d
): { doc: Json; bin: Uint8Array } {
	const positions = new Float32Array(shape.vertices.flatMap(([x, y, z]) => [x, z, -y]));
	const indices = new Uint32Array(shape.triangles.flat());
	const bin = new Uint8Array(positions.byteLength + indices.byteLength);
	bin.set(new Uint8Array(positions.buffer));
	bin.set(new Uint8Array(indices.buffer), positions.byteLength);
	const min = [0, 1, 2].map((k) =>
		Math.min(...shape.vertices.map((v) => [v[0], v[2], -v[1]][k]))
	);
	const max = [0, 1, 2].map((k) =>
		Math.max(...shape.vertices.map((v) => [v[0], v[2], -v[1]][k]))
	);
	const doc: Json = {
		asset: { version: '2.0' },
		scene: 0,
		scenes: [{ nodes: [0] }],
		nodes: [{ mesh: 0 }],
		meshes: [{ primitives: [{ attributes: { POSITION: 0 }, indices: 1 }] }],
		accessors: [
			{
				bufferView: 0,
				componentType: 5126,
				count: shape.vertices.length,
				type: 'VEC3',
				min,
				max
			},
			{ bufferView: 1, componentType: 5125, count: indices.length, type: 'SCALAR' }
		],
		bufferViews: [
			{ buffer: 0, byteOffset: 0, byteLength: positions.byteLength },
			{ buffer: 0, byteOffset: positions.byteLength, byteLength: indices.byteLength }
		],
		buffers: [{ byteLength: bin.length }]
	};
	return { doc: json(doc), bin };
}

const pad = (bytes: Uint8Array, fill: number) => {
	const out = new Uint8Array(Math.ceil(bytes.length / 4) * 4).fill(fill);
	out.set(bytes);
	return out;
};

export function glb(shape: Shape, json?: (doc: Json) => Json): Uint8Array {
	const { doc, bin } = gltfParts(shape, json);
	const text = pad(strToU8(JSON.stringify(doc)), 0x20);
	const body = pad(bin, 0);
	const out = new Uint8Array(12 + 8 + text.length + 8 + body.length);
	const view = new DataView(out.buffer);
	view.setUint32(0, 0x46546c67, true);
	view.setUint32(4, 2, true);
	view.setUint32(8, out.length, true);
	view.setUint32(12, text.length, true);
	view.setUint32(16, 0x4e4f534a, true);
	out.set(text, 20);
	view.setUint32(20 + text.length, body.length, true);
	view.setUint32(24 + text.length, 0x004e4942, true);
	out.set(body, 28 + text.length);
	return out;
}

/** A .gltf whose buffer is a `data:` URI (or `uri`, for a trap). */
export function gltfText(shape: Shape, uri?: string, json?: (doc: Json) => Json): Uint8Array {
	const { doc, bin } = gltfParts(shape, json);
	let binary = '';
	for (const b of bin) binary += String.fromCharCode(b);
	(doc.buffers as Json[])[0].uri = uri ?? `data:application/octet-stream;base64,${btoa(binary)}`;
	return strToU8(JSON.stringify(doc));
}
