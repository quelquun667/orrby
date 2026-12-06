import { BoxGeometry, Group, Mesh, MeshStandardMaterial, Texture } from 'three';
import { GLTFLoader } from 'three/examples/jsm/loaders/GLTFLoader.js';
import { describe, expect, it, vi } from 'vitest';
import { disposeObject } from './engine.ts';
import { cube, glb, gltfText, sphere } from './fixtures.ts';
import { fileAxesSize, fitView, sizeFigures, type Box } from './frame.ts';
import { checkGltf, checkGltfBytes, MAX_GLTF_OBJECTS } from './gltf-check.ts';
import { modelKeyAction, ROTATE_STEP } from './keys.ts';
import { DESKTOP_LIMITS, SMALL_LIMITS, modelFormat, tooLargeToView, viewLimits } from './limits.ts';
import { DEFAULT_MESH_LIMITS, MeshError } from './mesh.ts';
import { createUrlModifier, decideUri, REFUSED_URL } from './url.ts';

const code = (run: () => unknown) => {
	try {
		run();
	} catch (error) {
		if (error instanceof MeshError) return error.code;
		throw error;
	}
	return 'ok';
};

type Doc = Record<string, unknown>;
const doc = (change: (d: Doc) => void = () => {}): Doc => {
	const d: Doc = {
		asset: { version: '2.0' },
		scene: 0,
		scenes: [{ nodes: [0] }],
		nodes: [{ mesh: 0 }],
		meshes: [{ primitives: [{ attributes: { POSITION: 0 }, indices: 1 }] }],
		accessors: [
			{ count: 8, componentType: 5126, type: 'VEC3' },
			{ count: 36, componentType: 5125, type: 'SCALAR' }
		]
	};
	change(d);
	return d;
};

describe('checkGltf', () => {
	it('counts triangles per mode, and every instance of a mesh', () => {
		expect(checkGltf(doc(), DEFAULT_MESH_LIMITS)).toEqual({ triangles: 12 });
		const strips = doc((d) => {
			d.meshes = [
				{
					primitives: [
						{ attributes: { POSITION: 0 }, mode: 5 },
						{ attributes: { POSITION: 0 }, mode: 6 },
						{ attributes: { POSITION: 0 }, mode: 1 }
					]
				}
			];
			d.nodes = [{ children: [1, 2] }, { mesh: 0 }, { mesh: 0 }];
		});
		expect(checkGltf(strips, DEFAULT_MESH_LIMITS)).toEqual({ triangles: 24 });
	});

	it('refuses Draco, meshopt and quantized meshes, and accepts materials extensions', () => {
		for (const name of [
			'KHR_draco_mesh_compression',
			'EXT_meshopt_compression',
			'KHR_mesh_quantization'
		]) {
			expect(
				code(() =>
					checkGltf(
						doc((d) => (d.extensionsRequired = [name])),
						DEFAULT_MESH_LIMITS
					)
				)
			).toBe('unsupported');
		}
		const fine = doc(
			(d) => (d.extensionsRequired = ['KHR_materials_unlit', 'KHR_texture_transform'])
		);
		expect(code(() => checkGltf(fine, DEFAULT_MESH_LIMITS))).toBe('ok');
	});

	it('stops a cycle of nodes, and a node met twice on its own path', () => {
		const cycle = doc((d) => (d.nodes = [{ children: [1] }, { children: [0], mesh: 0 }]));
		expect(code(() => checkGltf(cycle, DEFAULT_MESH_LIMITS))).toBe('corrupt');
		const self = doc((d) => (d.nodes = [{ children: [0] }]));
		expect(code(() => checkGltf(self, DEFAULT_MESH_LIMITS))).toBe('corrupt');
	});

	it('refuses broken references and too many objects or triangles', () => {
		expect(
			code(() =>
				checkGltf(
					doc((d) => (d.nodes = [{ mesh: 3 }])),
					DEFAULT_MESH_LIMITS
				)
			)
		).toBe('corrupt');
		expect(
			code(() =>
				checkGltf(
					doc(
						(d) =>
							((d.meshes as Doc[])[0].primitives = [{ attributes: { POSITION: 7 } }])
					),
					DEFAULT_MESH_LIMITS
				)
			)
		).toBe('corrupt');
		expect(
			code(() =>
				checkGltf(
					doc((d) => (d.nodes = new Array(MAX_GLTF_OBJECTS + 1).fill({}))),
					DEFAULT_MESH_LIMITS
				)
			)
		).toBe('too_large');
		expect(code(() => checkGltf(doc(), { ...DEFAULT_MESH_LIMITS, maxTriangles: 11 }))).toBe(
			'too_large'
		);
		expect(code(() => checkGltf([], DEFAULT_MESH_LIMITS))).toBe('corrupt');
	});

	it('reads the scene, else every root node', () => {
		const roots = doc((d) => {
			delete d.scene;
			delete d.scenes;
			d.nodes = [{ mesh: 0, children: [1] }, { mesh: 0 }, { mesh: 0 }];
		});
		expect(checkGltf(roots, DEFAULT_MESH_LIMITS)).toEqual({ triangles: 36 });
	});

	it('does not parse a JSON over the limit', () => {
		const limits = { ...DEFAULT_MESH_LIMITS, maxJSON: 100 };
		expect(code(() => checkGltfBytes(gltfText(cube()), limits))).toBe('too_large');
		expect(code(() => checkGltfBytes(glb(cube()), limits))).toBe('too_large');
		const parse = vi.spyOn(JSON, 'parse');
		code(() => checkGltfBytes(glb(sphere()), limits));
		expect(parse).not.toHaveBeenCalled();
		parse.mockRestore();
	});

	it('refuses a GLB with Draco required', () => {
		const draco = glb(cube(), (d) => ({
			...d,
			extensionsRequired: ['KHR_draco_mesh_compression']
		}));
		expect(code(() => checkGltfBytes(draco, DEFAULT_MESH_LIMITS))).toBe('unsupported');
	});

	it('a GLB whose byteOffset is past its buffer fails in the loader, not the page', async () => {
		for (const offset of [2 ** 31, 2 ** 53]) {
			const bytes = glb(cube(), (d) => {
				(d.bufferViews as Doc[])[0].byteOffset = offset;
				return d;
			});
			expect(code(() => checkGltfBytes(bytes, DEFAULT_MESH_LIMITS))).toBe('ok');
			await expect(new GLTFLoader().parseAsync(bytes.slice().buffer, '')).rejects.toThrow();
		}
	});
});

describe('the URL modifier of the glTF loader', () => {
	it('turns a data: URI into a blob: URL, and revokes it when the view closes', () => {
		const made = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:x/1');
		const revoked = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {});
		const urls = createUrlModifier(null);
		expect(urls.modify('data:application/octet-stream;base64,AAAA')).toBe('blob:x/1');
		expect((made.mock.calls[0][0] as Blob).size).toBe(3);
		urls.revoke();
		expect(revoked).toHaveBeenCalledWith('blob:x/1');
		made.mockRestore();
		revoked.mockRestore();
	});

	it('gives a relative path to the route of files next to the model', () => {
		const urls = createUrlModifier(
			(path) => `/api/v1/nodes/n1/related?path=${encodeURIComponent(path)}`
		);
		expect(urls.modify('model.bin')).toBe('/api/v1/nodes/n1/related?path=model.bin');
		expect(urls.modify('textures/wood%20grain.png')).toBe(
			'/api/v1/nodes/n1/related?path=textures%2Fwood%20grain.png'
		);
		expect(urls.refused()).toBe(0);
	});

	it('refuses http:, https:, //, file:, "..", absolute paths and more than 4 segments, counted', () => {
		const urls = createUrlModifier(() => '/related');
		for (const uri of [
			'http://example.invalid/x.bin',
			'https://exemple.invalid/x.bin',
			'//example.invalid/x.bin',
			'file:///etc/passwd',
			'../secret.bin',
			'a/../../b.bin',
			'%2e%2e/secret.bin',
			'./../secret.bin',
			'.',
			'./',
			'/abs.bin',
			'a\\b.bin',
			'a/b/c/d/e.bin',
			'./a/b/c/d/e.bin',
			'a//b.bin'
		]) {
			expect(urls.modify(uri), uri).toBe(REFUSED_URL);
		}
		expect(urls.refused()).toBe(15);
	});

	it('drops the "." segments of a relative path: the server never sees one', () => {
		const urls = createUrlModifier((path) => `/related?path=${encodeURIComponent(path)}`);
		expect(urls.modify('./x.bin')).toBe('/related?path=x.bin');
		expect(urls.modify('./textures/./a.png')).toBe('/related?path=textures%2Fa.png');
		expect(urls.modify('%2e/x.bin')).toBe('/related?path=x.bin');
		expect(urls.modify('./a/b/c/d.bin')).toBe('/related?path=a%2Fb%2Fc%2Fd.bin');
		expect(urls.refused()).toBe(0);
	});

	it('lets the blob: URLs of the loader itself through, and counts a relative path with no route', () => {
		expect(decideUri('blob:http://x/1')).toEqual({ kind: 'blob' });
		const urls = createUrlModifier(null);
		expect(urls.modify('model.bin')).toBe(REFUSED_URL);
		expect(urls.refused()).toBe(1);
	});
});

describe('viewLimits and what is fetched', () => {
	it('gives 200 MiB and 3 M triangles on a desktop, 64 MiB and 1 M on a phone or 4 GB', () => {
		expect(viewLimits({ coarse: false })).toEqual({
			maxBytes: 200 * 2 ** 20,
			maxTriangles: 3_000_000
		});
		expect(viewLimits({ coarse: false, deviceMemory: 8 })).toBe(DESKTOP_LIMITS);
		expect(viewLimits({ coarse: true })).toEqual({
			maxBytes: 64 * 2 ** 20,
			maxTriangles: 1_000_000
		});
		expect(viewLimits({ coarse: false, deviceMemory: 4 })).toBe(SMALL_LIMITS);
		expect(viewLimits({ coarse: false, deviceMemory: 2 })).toBe(SMALL_LIMITS);
	});

	it('refuses by size, and a binary STL by the triangles its size gives', () => {
		expect(tooLargeToView('glb', 200 * 2 ** 20, DESKTOP_LIMITS)).toBe(false);
		expect(tooLargeToView('glb', 200 * 2 ** 20 + 1, DESKTOP_LIMITS)).toBe(true);
		const stl = (n: number) => 84 + 50 * n;
		expect(tooLargeToView('stl', stl(1_000_000), SMALL_LIMITS)).toBe(false);
		expect(tooLargeToView('stl', stl(1_000_001), SMALL_LIMITS)).toBe(true);
		expect(tooLargeToView('obj', stl(1_000_001), SMALL_LIMITS)).toBe(false);
	});

	it('knows the format by type, else by extension when the type says nothing', () => {
		expect(modelFormat('a.bin', 'model/gltf-binary')).toBe('glb');
		expect(modelFormat('part.STL', 'text/plain; charset=utf-8')).toBe('stl');
		expect(modelFormat('part.obj', 'application/octet-stream')).toBe('obj');
		expect(modelFormat('print.3mf', 'application/zip')).toBe('3mf');
		expect(modelFormat('scene.gltf', 'application/json')).toBe('gltf');
		expect(modelFormat('photo.stl', 'image/png')).toBeNull();
		expect(modelFormat('notes.txt', 'text/plain')).toBeNull();
	});
});

describe('the keys of the 3D view', () => {
	const key = (k: string, more: Partial<KeyboardEvent> = {}) =>
		modelKeyAction({
			key: k,
			shiftKey: false,
			ctrlKey: false,
			metaKey: false,
			altKey: false,
			...more
		});

	it('turns by 15 degrees with an arrow, moves with Shift, zooms with + and -, recentres with 0', () => {
		expect(key('ArrowLeft')).toEqual({ kind: 'rotate', left: -ROTATE_STEP, up: 0 });
		expect(ROTATE_STEP).toBeCloseTo((15 * Math.PI) / 180);
		expect(key('ArrowUp', { shiftKey: true })?.kind).toBe('pan');
		expect(key('+')).toEqual({ kind: 'zoom', factor: 1.25 });
		expect(key('-')).toEqual({ kind: 'zoom', factor: 0.8 });
		expect(key('0')).toEqual({ kind: 'reset' });
	});

	it('leaves other keys and shortcuts to the page', () => {
		expect(key('Escape')).toBeNull();
		expect(key('i')).toBeNull();
		expect(key('ArrowLeft', { ctrlKey: true })).toBeNull();
	});
});

describe('framing and the size line', () => {
	const box: Box = { min: [-1, -2, -3], max: [1, 2, 3] };

	it('looks at the centre from (1, 1, 1), far enough to fit the box with the margin', () => {
		const start = fitView(box, 35, 1.5)!;
		expect(start.target).toEqual([0, 0, 0]);
		const [x, y, z] = start.position;
		expect(x).toBeCloseTo(y);
		expect(y).toBeCloseTo(z);
		const distance = Math.hypot(x, y, z);
		const radius = Math.hypot(2, 4, 6) / 2;
		// The sphere around the box fits the vertical field less 8 % on each side.
		expect(radius / distance).toBeCloseTo(Math.sin((35 * Math.PI) / 360) * 0.84, 5);
		expect(start.near).toBeGreaterThan(0);
		expect(start.far).toBeGreaterThan(distance + radius);
	});

	it('gives the same framing to a moved or scaled model, scaled', () => {
		const moved = fitView({ min: [9, 8, 7], max: [11, 12, 13] }, 35, 1)!;
		const here = fitView(box, 35, 1)!;
		const offset = (s: typeof here) => s.position.map((v, k) => v - s.target[k]);
		offset(moved).forEach((v, k) => expect(v).toBeCloseTo(offset(here)[k], 9));
		const big = fitView({ min: [-10, -20, -30], max: [10, 20, 30] }, 35, 1)!;
		expect(big.position[0]).toBeCloseTo(here.position[0] * 10);
	});

	it('frames a flat box and a point without dividing by zero, and refuses one that is not finite', () => {
		expect(
			fitView({ min: [0, 0, 0], max: [0, 0, 0] }, 35, 1)!.position.every(Number.isFinite)
		).toBe(true);
		expect(
			fitView({ min: [0, 0, 0], max: [1, 1, 0] }, 35, 1)!.position.every(Number.isFinite)
		).toBe(true);
		expect(
			fitView({ min: [-1e30, 0, 0], max: [1e30, 1, 1] }, 35, 1)!.position.every(
				Number.isFinite
			)
		).toBe(true);
		expect(fitView({ min: [NaN, 0, 0], max: [1, 1, 1] }, 35, 1)).toBeNull();
	});

	it('gives the sides in the file axes, to 3 significant digits', () => {
		// An STL 120 x 80 x 45 (Z up) is 120 wide, 45 high and 80 deep in the view.
		const view: Box = { min: [0, 0, -80], max: [120, 45, 0] };
		expect(fileAxesSize(view, 'stl')).toEqual([120, 80, 45]);
		expect(fileAxesSize(view, 'glb')).toEqual([120, 45, 80]);
		expect(sizeFigures([2, 2, 2.00004], 12, 'en')).toEqual({
			x: '2',
			y: '2',
			z: '2',
			triangles: '12'
		});
		const fr = sizeFigures([123.456, 0.012345, 98765], 12480, 'fr');
		expect([fr.x, fr.y, fr.z]).toEqual(['123', '0,0123', '98 800']);
		expect(fr.triangles).toBe('12 480');
	});
});

describe('freeing the resources', () => {
	it('disposes every geometry, material and texture, and closes decoded pictures', () => {
		const root = new Group();
		const texture = new Texture();
		const close = vi.fn();
		texture.source.data = { close, width: 1, height: 1 };
		const material = new MeshStandardMaterial({ map: texture });
		const geometry = new BoxGeometry();
		const child = new Mesh(new BoxGeometry(), [new MeshStandardMaterial(), material]);
		root.add(new Mesh(geometry, new MeshStandardMaterial()), child);
		const events: string[] = [];
		for (const target of [geometry, child.geometry, material, texture]) {
			target.addEventListener('dispose', () => events.push(String(target.type)));
		}
		disposeObject(root);
		expect(events).toHaveLength(4);
		expect(close).toHaveBeenCalledOnce();
	});
});
