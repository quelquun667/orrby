import { readFileSync } from 'node:fs';
import { strToU8, zipSync } from 'three/examples/jsm/libs/fflate.module.js';
import { describe, expect, it } from 'vitest';
import { MAX_GLTF_PRIM_INSTANCES, checkGltf, checkGltfBytes } from './gltf-check.ts';
import { DEFAULT_MESH_LIMITS, MeshError, type MeshLimits } from './mesh.ts';
import { readMesh } from './read.ts';
import { XmlStream } from './threemf.ts';

/*
 * The table both readers answer the same: the server's (internal/model3d,
 * TestCrossTable) and these. The cases and their verdicts are written in
 * internal/model3d/cross_test.go; this reads the file it writes.
 */
interface CrossCase {
	name: string;
	format: 'stl' | 'obj' | '3mf' | 'gltf' | 'glb';
	data: string;
	want: 'ok' | 'corrupt' | 'too_large' | 'unsupported';
	triangles: number;
	max_triangles?: number;
}

const CASES: CrossCase[] = JSON.parse(
	readFileSync(
		new URL('../../../../../internal/model3d/testdata/cross.json', import.meta.url),
		'utf8'
	)
);

const bytesOf = (base64: string) => Uint8Array.from(atob(base64), (c) => c.charCodeAt(0));

function answer(c: CrossCase): { verdict: string; triangles: number } {
	const limits: MeshLimits = { ...DEFAULT_MESH_LIMITS };
	if (c.max_triangles) limits.maxTriangles = c.max_triangles;
	const bytes = bytesOf(c.data);
	if (c.format === 'gltf' || c.format === 'glb') {
		try {
			return { verdict: 'ok', triangles: checkGltfBytes(bytes, limits).triangles };
		} catch (error) {
			if (error instanceof MeshError) return { verdict: error.code, triangles: 0 };
			throw error;
		}
	}
	const got = readMesh({ format: c.format, bytes: bytes.slice().buffer, limits });
	if ('error' in got) return { verdict: got.error, triangles: 0 };
	return { verdict: 'ok', triangles: got.indices.length / 3 };
}

describe('the table shared with the server (internal/model3d/testdata/cross.json)', () => {
	it('has at least 20 cases', () => {
		expect(CASES.length).toBeGreaterThanOrEqual(20);
	});

	it.each(CASES.map((c) => [c.name, c] as const))('%s', (_, c) => {
		expect(answer(c)).toEqual({
			verdict: c.want,
			triangles: c.want === 'ok' ? c.triangles : 0
		});
	});
});

const code = (run: () => unknown) => {
	try {
		run();
		return 'ok';
	} catch (error) {
		if (error instanceof MeshError) return error.code;
		throw error;
	}
};

describe('XmlStream', () => {
	const feed = (xml: string, maxTokens = Infinity) =>
		code(() => {
			const stream = new XmlStream(() => {}, maxTokens);
			const bytes = strToU8(xml);
			// In pieces, as the inflater gives them.
			for (let at = 0; at < bytes.length; at += 4096)
				stream.push(bytes.subarray(at, at + 4096));
			stream.push(new Uint8Array(0), true);
		});

	it('takes a token of 64 KiB, and refuses a tag or a run of text longer, as corrupt', () => {
		const tag = (n: number) => `<x a="${'a'.repeat(n - 9)}"/>`;
		expect(tag(65_536).length).toBe(65_536);
		expect(feed(`<r>${tag(65_536)}</r>`)).toBe('ok');
		expect(feed(`<r>${tag(65_537)}</r>`)).toBe('corrupt');
		expect(feed(`<r>${'a'.repeat(65_536)}</r>`)).toBe('ok');
		expect(feed(`<r>${'a'.repeat(65_537)}</r>`)).toBe('corrupt');
	});

	it('counts the tokens as encoding/xml does: an empty tag 2, a run of text 1', () => {
		// <?xml?> 1, <r> 1, "t" 1, <a/> 2, <!-- --> 1, </r> 1: 7.
		const xml = '<?xml version="1.0"?><r>t<a/><!-- c --></r>';
		expect(feed(xml, 7)).toBe('ok');
		expect(feed(xml, 6)).toBe('too_large');
	});

	it('stops a bomb of empty tags at 16 tokens a triangle and 2^20 more, quickly', () => {
		const limits: MeshLimits = { ...DEFAULT_MESH_LIMITS, maxTriangles: 1000 };
		const tri =
			'<object id="1"><mesh><vertices><vertex x="0" y="0" z="0"/><vertex x="1" y="0" z="0"/><vertex x="0" y="1" z="0"/></vertices><triangles><triangle v1="0" v2="1" v3="2"/></triangles></mesh></object>';
		const model = (tags: number) =>
			`<model xmlns="http://schemas.microsoft.com/3dmanufacturing/core/2015/02"><resources>${tri}${'<a/>'.repeat(tags)}</resources><build><item objectid="1"/></build></model>`;
		const rels =
			'<Relationships><Relationship Target="/3D/3dmodel.model" Id="r" Type="http://schemas.microsoft.com/3dmanufacturing/2013/01/3dmodel"/></Relationships>';
		const file = (tags: number) =>
			zipSync({ '_rels/.rels': strToU8(rels), '3D/3dmodel.model': strToU8(model(tags)) });
		const read = (tags: number) =>
			readMesh({ format: '3mf', bytes: file(tags).slice().buffer, limits });
		// 16 x 1000 + 2^20 = 1 064 576 tokens; the rest of the model part is 24.
		expect(read(532_276)).toMatchObject({ dropped: 0 });
		const started = performance.now();
		expect(read(532_277)).toEqual({ error: 'too_large' });
		expect(performance.now() - started).toBeLessThan(5_000);
	});
});

describe('checkGltf, every node visit counted', () => {
	// With `mesh`, a second root holds the mesh once: one triangle, so that the scene is
	// not empty, whatever the levels (the primitive instances have their own limit).
	// `instances` puts the mesh on the last level instead: one instance per path.
	const shared = (depth: number, mesh = false, instances = false) => ({
		asset: { version: '2.0' },
		scene: 0,
		scenes: [{ nodes: mesh && !instances ? [0, depth] : [0] }],
		nodes: [
			...Array.from({ length: depth }, (_, i) =>
				i + 1 < depth ? { children: [i + 1, i + 1] } : mesh && instances ? { mesh: 0 } : {}
			),
			...(mesh && !instances ? [{ mesh: 0 }] : [])
		],
		meshes: [{ primitives: [{ attributes: { POSITION: 0 } }] }],
		// A mesh of one triangle on the last level: a scene with none is corrupt.
		accessors: [{ count: mesh ? 3 : 0 }]
	});

	it('refuses 32 levels of empty nodes, each holding the next twice, before the loader', () => {
		const started = performance.now();
		expect(code(() => checkGltf(shared(32), DEFAULT_MESH_LIMITS))).toBe('too_large');
		expect(performance.now() - started).toBeLessThan(2_000);
	});

	it('walks 19 levels, under the 1 000 000 visits of the server, not 20', () => {
		// 2^19 - 1 visits in all (524 287, and one for the mesh); 2^20 - 1 is over (1 048 575).
		expect(checkGltf(shared(19, true), DEFAULT_MESH_LIMITS)).toEqual({ triangles: 1 });
		expect(code(() => checkGltf(shared(20, true), DEFAULT_MESH_LIMITS))).toBe('too_large');
	});

	it('refuses 262 144 primitive instances, a mesh on every path of 19 levels', () => {
		// Under the 1 000 000 visits, over the 100 000 primitive instances.
		expect(code(() => checkGltf(shared(19, true, true), DEFAULT_MESH_LIMITS))).toBe(
			'too_large'
		);
		expect(MAX_GLTF_PRIM_INSTANCES).toBe(100_000);
	});

	it('refuses 22 levels (4 M visits) at the limit: by the answer, not by a hang', () => {
		// Without the limit the walk ends (4 194 303 visits, some seconds) and answers
		// "ok" or "corrupt": the assertion fails, where 32 levels (2^32) would never end.
		const started = performance.now();
		expect(code(() => checkGltf(shared(22, true), DEFAULT_MESH_LIMITS))).toBe('too_large');
		expect(performance.now() - started).toBeLessThan(2_000);
	});

	it('refuses a scene with no triangle, as the server', () => {
		expect(code(() => checkGltf(shared(1), DEFAULT_MESH_LIMITS))).toBe('corrupt');
		expect(code(() => checkGltf(shared(3), DEFAULT_MESH_LIMITS))).toBe('corrupt');
	});
});
