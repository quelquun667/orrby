import {
	BoxGeometry,
	Group,
	Mesh,
	MeshPhysicalMaterial,
	MeshStandardMaterial,
	Texture,
	type Material,
	type Scene,
	type WebGLRenderer
} from 'three';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createEngine } from './engine.ts';

/*
 * A glTF material without values is a metal (metalness 1). The view has no
 * environment for a metal to reflect, so its facets in the shade would be
 * black: the metalness of a glTF is capped, and nothing else is touched.
 */

const loader = vi.hoisted(() => ({ scene: null as unknown }));
vi.mock('three/examples/jsm/loaders/GLTFLoader.js', () => ({
	GLTFLoader: class {
		async parseAsync() {
			return { scene: loader.scene };
		}
	}
}));

function modelOf(...materials: Material[]) {
	const group = new Group();
	for (const material of materials) group.add(new Mesh(new BoxGeometry(2, 2, 2), material));
	return group;
}

function rig() {
	const scenes: Scene[] = [];
	const renderer = {
		setPixelRatio() {},
		setClearColor() {},
		setSize() {},
		render(scene: Scene) {
			scenes.push(scene);
		},
		dispose() {},
		forceContextLoss() {}
	} as unknown as WebGLRenderer;
	const engine = createEngine(document.createElement('canvas'), {
		onContextLost() {},
		renderer: () => renderer
	});
	return { engine, scene: () => scenes.at(-1)! };
}

/** The metalness of the first mesh the renderer was given. */
function metalnessOf(scene: Scene, index = 0) {
	const meshes: Mesh[] = [];
	scene.traverse((o) => (o as Mesh).isMesh && meshes.push(o as Mesh));
	return (meshes[index].material as MeshStandardMaterial).metalness;
}

beforeEach(() => {
	vi.stubGlobal('requestAnimationFrame', (f: () => void) => {
		f();
		return 0;
	});
	vi.stubGlobal('cancelAnimationFrame', () => {});
});

afterEach(() => vi.unstubAllGlobals());

describe('the metalness of a glTF', () => {
	it('is at most 0.4 for the default material of the loader (metalness 1)', async () => {
		loader.scene = modelOf(new MeshStandardMaterial({ metalness: 1, roughness: 1 }));
		const { engine, scene } = rig();
		await engine.showGltf(new ArrayBuffer(8), null);
		expect(metalnessOf(scene())).toBe(0.4);
	});

	it('is capped for a physical material too, and for every material of a mesh', async () => {
		const physical = new MeshPhysicalMaterial({ metalness: 0.9 });
		const second = new MeshStandardMaterial({ metalness: 1 });
		const mesh = new Mesh(new BoxGeometry(1, 1, 1), [physical, second]);
		loader.scene = new Group().add(mesh);
		const { engine } = rig();
		await engine.showGltf(new ArrayBuffer(8), null);
		expect(physical.metalness).toBe(0.4);
		expect(second.metalness).toBe(0.4);
	});

	it('stays as it is below the limit, 0 included', async () => {
		loader.scene = modelOf(
			new MeshStandardMaterial({ metalness: 0 }),
			new MeshStandardMaterial({ metalness: 0.25 })
		);
		const { engine, scene } = rig();
		await engine.showGltf(new ArrayBuffer(8), null);
		expect(metalnessOf(scene(), 0)).toBe(0);
		expect(metalnessOf(scene(), 1)).toBe(0.25);
	});

	it('is not touched for a material that has an environment map of its own', async () => {
		const own = new MeshStandardMaterial({ metalness: 1 });
		own.envMap = new Texture();
		loader.scene = modelOf(own);
		const { engine } = rig();
		await engine.showGltf(new ArrayBuffer(8), null);
		expect(own.metalness).toBe(1);
	});

	it('is not touched for a material that is not a standard one', async () => {
		const flat = Object.assign(new MeshStandardMaterial(), { isMeshStandardMaterial: false });
		flat.metalness = 1;
		loader.scene = modelOf(flat);
		const { engine } = rig();
		await engine.showGltf(new ArrayBuffer(8), null);
		expect(flat.metalness).toBe(1);
	});

	it('is the one of the view for an STL, an OBJ or a 3MF: not metal, not changed', () => {
		const { engine, scene } = rig();
		engine.showMesh(new Float32Array([0, 0, 0, 1, 0, 0, 0, 1, 0]), new Uint32Array([0, 1, 2]));
		const mesh = scene().children.find((c) => (c as Mesh).isMesh) as Mesh;
		const material = mesh.material as MeshStandardMaterial;
		expect(material.metalness).toBe(0);
		expect(material.roughness).toBe(0.65);
	});
});
