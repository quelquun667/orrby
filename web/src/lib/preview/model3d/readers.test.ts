import { strToU8, zipSync } from 'three/examples/jsm/libs/fflate.module.js';
import { describe, expect, it } from 'vitest';
import {
	cube,
	glb,
	gltfText,
	modelXml,
	objText,
	sphere,
	stlBinary,
	stlText,
	threeMf,
	zipEndAnnouncing
} from './fixtures.ts';
import { meshBounds } from './frame.ts';
import { DEFAULT_MESH_LIMITS, type MeshLimits } from './mesh.ts';
import { readMesh, type WorkerResponse } from './read.ts';
import { checkGltfBytes } from './gltf-check.ts';

/*
 * The worker's readers, on files written here: a cube and a sphere in each
 * format, and the traps of the server's samples. The rules are the server's
 * (internal/model3d): Z-up formats turned Y-up, triangles counted before
 * anything is allocated, a 3MF never trusted for its sizes.
 */
const read = (format: 'stl' | 'obj' | '3mf', bytes: Uint8Array, limits = DEFAULT_MESH_LIMITS) =>
	readMesh({ format, bytes: bytes.slice().buffer, limits });

function mesh(answer: WorkerResponse) {
	if ('error' in answer) throw new Error(`expected a mesh, got ${answer.error}`);
	return answer;
}

const SPHERE = sphere();
const CUBE = cube(2);
const STL_LIKE: [string, (s: typeof CUBE) => Uint8Array, 'stl' | 'obj' | '3mf'][] = [
	['STL text', (s) => stlText(s), 'stl'],
	['STL binary', (s) => stlBinary(s), 'stl'],
	['OBJ', (s) => objText(s), 'obj'],
	['3MF', (s) => threeMf(modelXml(s)), '3mf']
];

describe('the readers of the worker, on a cube and a sphere', () => {
	it.each(STL_LIKE)('%s: the cube has 12 triangles, 2 units a side, Y-up', (_, write, format) => {
		const m = mesh(read(format, write(CUBE)));
		expect(m.indices.length / 3).toBe(12);
		expect(m.dropped).toBe(0);
		expect(meshBounds(m.positions, m.indices)).toEqual({ min: [-1, -1, -1], max: [1, 1, 1] });
		for (const i of m.indices) expect(i).toBeLessThan(m.positions.length / 3);
	});

	it.each(STL_LIKE)('%s: the sphere has 3 968 triangles', (_, write, format) => {
		const m = mesh(read(format, write(SPHERE)));
		expect(m.indices.length / 3).toBe(3968);
		const box = meshBounds(m.positions, m.indices)!;
		for (const k of [0, 1, 2]) {
			expect(box.max[k]).toBeCloseTo(1, 2);
			expect(box.min[k]).toBeCloseTo(-1, 2);
		}
	});

	it('turns a Z-up STL and 3MF Y-up, and leaves an OBJ as it is', () => {
		const tall = {
			vertices: [
				[0, 0, 0],
				[1, 0, 0],
				[0, 0, 5]
			],
			triangles: [[0, 1, 2]]
		};
		for (const [format, bytes] of [
			['stl', stlBinary(tall)],
			['3mf', threeMf(modelXml(tall))]
		] as const) {
			const box = meshBounds(
				...(Object.values(mesh(read(format, bytes))).slice(0, 2) as [
					Float32Array,
					Uint32Array
				])
			)!;
			// Z = 5 in the file is the height: Y in the view.
			expect(box.max[1]).toBe(5);
		}
		const obj = mesh(read('obj', strToU8('v 0 0 0\nv 1 0 0\nv 0 5 0\nf 1 2 3\n')));
		expect(meshBounds(obj.positions, obj.indices)!.max[1]).toBe(5);
	});

	it('transfers the arrays: the answer holds typed arrays of their exact length', () => {
		const m = mesh(read('obj', objText(CUBE)));
		expect(m.positions).toBeInstanceOf(Float32Array);
		expect(m.indices).toBeInstanceOf(Uint32Array);
		expect(m.positions.buffer.byteLength).toBe(m.positions.byteLength);
		expect(m.indices.buffer.byteLength).toBe(m.indices.byteLength);
	});
});

describe('STL', () => {
	it('reads as text a binary whose header says "solid" but whose size is wrong, and fails cleanly', () => {
		const bytes = stlBinary(CUBE);
		bytes.set(strToU8('solid trap'), 0);
		expect(read('stl', bytes.subarray(0, bytes.length - 1))).toEqual({ error: 'corrupt' });
	});

	it('refuses a count of 0xFFFFFFFF that the size does not hold', () => {
		expect(read('stl', stlBinary(CUBE, 0xffffffff))).toEqual({ error: 'corrupt' });
	});

	it('refuses more triangles than the limit before reading them', () => {
		const limits: MeshLimits = { ...DEFAULT_MESH_LIMITS, maxTriangles: 11 };
		expect(read('stl', stlBinary(CUBE), limits)).toEqual({ error: 'too_large' });
		expect(read('stl', stlText(CUBE), limits)).toEqual({ error: 'too_large' });
	});

	it('refuses a facet without 3 vertices, a line over 64 KiB, and what is not an STL', () => {
		expect(
			read(
				'stl',
				strToU8(
					'solid x\nfacet normal 0 0 1\nouter loop\nvertex 0 0 0\nvertex 1 0 0\nendloop\nendfacet\nendsolid\n'
				)
			)
		).toEqual({ error: 'corrupt' });
		expect(read('stl', strToU8(`solid x\n${' '.repeat(70_000)}\nendsolid\n`))).toEqual({
			error: 'corrupt'
		});
		expect(read('stl', strToU8('hello'))).toEqual({ error: 'corrupt' });
	});
});

describe('OBJ', () => {
	it('reads every form of index, negative ones and polygons as fans', () => {
		const text =
			'v 0 0 0\nv 1 0 0\nv 1 1 0\nv 0 1 0 1.0\nvt 0 0\nf 1/1 2/1/1 3//1 4\nf -4 -3 -2\n';
		const m = mesh(read('obj', strToU8(text)));
		expect([...m.indices]).toEqual([0, 1, 2, 0, 2, 3, 0, 1, 2]);
	});

	it('refuses an index out of bounds, and the index 0', () => {
		expect(read('obj', objText(CUBE, ['1 2 9']))).toEqual({ error: 'corrupt' });
		expect(read('obj', objText(CUBE, ['0 1 2']))).toEqual({ error: 'corrupt' });
		expect(read('obj', objText(CUBE, ['-9 1 2']))).toEqual({ error: 'corrupt' });
		expect(read('obj', objText(CUBE, ['-0 1 2']))).toEqual({ error: 'corrupt' });
	});

	// As the server (internal/model3d/obj.go): a positive index is checked
	// against every vertex of the file, so a face may come before its
	// vertices; a "+" sign is read as the server's reader reads it.
	it('accepts a face before its vertices, and a + sign, as the server does', () => {
		const m = mesh(read('obj', strToU8('f 1 2 +3\nv 0 0 0\nv 1 0 0\nv 0 1 0\n')));
		expect([...m.indices]).toEqual([0, 1, 2]);
		expect(read('obj', strToU8('f 1 2 4\nv 0 0 0\nv 1 0 0\nv 0 1 0\n'))).toEqual({
			error: 'corrupt'
		});
		// A negative index counts back from the vertices read so far.
		expect(read('obj', strToU8('f -1 -2 -3\nv 0 0 0\nv 1 0 0\nv 0 1 0\n'))).toEqual({
			error: 'corrupt'
		});
	});

	it('caps the vertices at 3 x the triangles allowed', () => {
		const limits: MeshLimits = { ...DEFAULT_MESH_LIMITS, maxTriangles: 2 };
		expect(read('obj', objText(CUBE), limits)).toEqual({ error: 'too_large' });
	});
});

describe('NaN and Inf', () => {
	it('drops the triangles that touch a coordinate that is not finite, and keeps the rest', () => {
		const shape = {
			vertices: [
				[0, 0, 0],
				[1, 0, 0],
				[0, 1, 0],
				[NaN, 0, 0],
				[0, Infinity, 0]
			],
			triangles: [
				[0, 1, 2],
				[0, 1, 3],
				[0, 4, 2]
			]
		};
		for (const [format, bytes] of [
			['stl', stlBinary(shape)],
			['stl', stlText(shape)],
			['obj', objText(shape)],
			['3mf', threeMf(modelXml(shape))]
		] as const) {
			const m = mesh(read(format, bytes));
			expect(m.indices.length).toBe(3);
			expect(m.dropped).toBe(2);
			expect(m.positions.every(Number.isFinite)).toBe(true);
		}
	});

	it('is corrupt when no triangle is left', () => {
		const shape = {
			vertices: [
				[NaN, 0, 0],
				[1, 0, 0],
				[0, 1, 0]
			],
			triangles: [[0, 1, 2]]
		};
		expect(read('stl', stlBinary(shape))).toEqual({ error: 'corrupt' });
	});
});

describe('3MF', () => {
	it('follows components and transforms, and expands every instance', () => {
		const components = `<object id="2" type="model"><components><component objectid="1" transform="1 0 0 0 1 0 0 0 1 10 0 0"/><component objectid="1"/></components></object>`;
		const m = mesh(
			read(
				'3mf',
				threeMf(
					modelXml(
						CUBE,
						components,
						'<item objectid="2" transform="1 0 0 0 1 0 0 0 1 0 0 5"/>'
					)
				)
			)
		);
		expect(m.indices.length / 3).toBe(24);
		// x from -1 to 11; z (the file's height) from 4 to 6, Y in the view.
		expect(meshBounds(m.positions, m.indices)).toEqual({ min: [-1, 4, -1], max: [11, 6, 1] });
	});

	it('stops a cycle of components at the depth limit, as corrupt', () => {
		const cycle = `<object id="2"><components><component objectid="3"/></components></object><object id="3"><components><component objectid="2"/></components></object>`;
		expect(read('3mf', threeMf(modelXml(CUBE, cycle, '<item objectid="2"/>')))).toEqual({
			error: 'corrupt'
		});
	});

	it('counts the instances before copying them', () => {
		// 2^20 instances of 12 triangles, announced by 20 levels of two components.
		let extra = '';
		for (let level = 2; level <= 21; level++) {
			extra += `<object id="${level}"><components><component objectid="${level - 1}"/><component objectid="${level - 1}"/></components></object>`;
		}
		expect(read('3mf', threeMf(modelXml(CUBE, extra, '<item objectid="21"/>')))).toEqual({
			error: 'too_large'
		});
	});

	it('refuses an unknown object and a vertex index out of bounds', () => {
		expect(read('3mf', threeMf(modelXml(CUBE, '', '<item objectid="9"/>')))).toEqual({
			error: 'corrupt'
		});
		const bad = { vertices: CUBE.vertices, triangles: [[0, 1, 8]] };
		expect(read('3mf', threeMf(modelXml(bad)))).toEqual({ error: 'corrupt' });
	});

	it('stops a zip bomb at the inflated limit, all parts together', () => {
		// 8 MiB of spaces after the model, in runs under the 64 KiB of one XML
		// token: a few KiB once compressed.
		const model = strToU8(modelXml(CUBE) + ('<!---->' + ' '.repeat(60_000)).repeat(140));
		const bytes = threeMf(model, 9);
		expect(bytes.length).toBeLessThan(64 * 1024);
		const limits: MeshLimits = { ...DEFAULT_MESH_LIMITS, maxInflated: 2 ** 20 };
		expect(read('3mf', bytes, limits)).toEqual({ error: 'too_large' });
		expect(mesh(read('3mf', bytes)).indices.length).toBe(36);
	});

	it('counts the inflated bytes of every part together, not each part alone', () => {
		const model = modelXml(CUBE);
		const size = strToU8(model).length;
		const limits = (max: number): MeshLimits => ({ ...DEFAULT_MESH_LIMITS, maxInflated: max });
		// The model alone fits; with _rels/.rels read before it, the file does not.
		expect(read('3mf', threeMf(model), limits(size + 10))).toEqual({ error: 'too_large' });
		expect(mesh(read('3mf', threeMf(model), limits(size + 4096))).indices.length).toBe(36);
	});

	it('refuses a directory of 100 000 entries before reading it', () => {
		expect(read('3mf', zipEndAnnouncing(100_000))).toEqual({ error: 'too_large' });
	});

	it('leaves out the parts of other model files (Production extension), counted', () => {
		const items = '<item objectid="1"/><item objectid="1" p:path="/3D/other.model"/>';
		const m = mesh(read('3mf', threeMf(modelXml(CUBE, '', items))));
		expect(m.indices.length / 3).toBe(12);
		expect(m.dropped).toBe(1);
	});

	it('refuses an encrypted part and what is not a zip', () => {
		const bytes = threeMf(modelXml(CUBE), 0);
		const view = new DataView(bytes.buffer);
		// Set the "encrypted" flag of every central directory entry.
		for (let at = 0; at + 4 <= bytes.length; at++) {
			if (view.getUint32(at, true) === 0x02014b50) view.setUint16(at + 8, 1, true);
		}
		expect(read('3mf', bytes)).toEqual({ error: 'unsupported' });
		expect(read('3mf', strToU8('not a zip at all, not a zip at all'))).toEqual({
			error: 'corrupt'
		});
	});

	// As the server (internal/model3d/threemf.go and zip.go): _rels/.rels is
	// required, its first 3D model relationship wins, a key store is not
	// supported, part names are found whatever their case, and the central
	// directory is read only as far as the part.
	it('reads the parts as the server finds them', () => {
		const model = strToU8(modelXml(CUBE));
		const rel = (target: string, more = '') =>
			strToU8(
				`<Relationships>${more}<Relationship Target="${target}" Id="r" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/></Relationships>`
			);
		expect(read('3mf', zipSync({ '3D/3dmodel.model': model }))).toEqual({ error: 'corrupt' });
		expect(
			read(
				'3mf',
				zipSync({ '_rels/.rels': strToU8('<Relationships/>'), '3D/3dmodel.model': model })
			)
		).toEqual({
			error: 'corrupt'
		});
		const twice = zipSync({
			'_rels/.rels': strToU8(
				'<Relationships><Relationship Target="/3D/a.model" Id="a" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/>' +
					'<Relationship Target="/3D/b.model" Id="b" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/></Relationships>'
			),
			'3D/a.model': model,
			'3D/b.model': strToU8('not xml <<<')
		});
		expect(mesh(read('3mf', twice)).indices.length).toBe(36);
		const keystore =
			'<Relationship Target="/Secure/keystore.xml" Id="k" Type="http://schemas.microsoft.com/3dmanufacturing/2017/01/keystore"/>';
		expect(
			read(
				'3mf',
				zipSync({
					'_rels/.rels': rel('/3D/3dmodel.model', keystore),
					'3D/3dmodel.model': model
				})
			)
		).toEqual({
			error: 'unsupported'
		});
		expect(
			mesh(
				read(
					'3mf',
					zipSync({ '_rels/.rels': rel('/3D/3DModel.model'), '3D/3dmodel.model': model })
				)
			).indices.length
		).toBe(36);
	});

	it('refuses an end record that names several disks, and a directory past it', () => {
		const bytes = threeMf(modelXml(CUBE), 0);
		const view = new DataView(bytes.buffer);
		const end = bytes.length - 22;
		expect(view.getUint32(end, true)).toBe(0x06054b50);
		const disks = bytes.slice();
		new DataView(disks.buffer).setUint16(end + 4, 1, true);
		expect(read('3mf', disks)).toEqual({ error: 'corrupt' });
		const past = bytes.slice();
		const pv = new DataView(past.buffer);
		pv.setUint32(end + 12, pv.getUint32(end + 12, true) + 1, true);
		expect(read('3mf', past)).toEqual({ error: 'corrupt' });
	});

	it('refuses a tag longer than 64 KiB', () => {
		const model = modelXml(CUBE).replace('<build>', `<build note="${'x'.repeat(70_000)}">`);
		expect(read('3mf', threeMf(model))).toEqual({
			error: 'corrupt'
		});
	});
});

describe('glTF before the loader (checkGltfBytes)', () => {
	it('counts the triangles of a .glb and of a .gltf with a data: buffer', () => {
		expect(checkGltfBytes(glb(SPHERE), DEFAULT_MESH_LIMITS)).toEqual({ triangles: 3968 });
		expect(checkGltfBytes(gltfText(CUBE), DEFAULT_MESH_LIMITS)).toEqual({ triangles: 12 });
	});
});
