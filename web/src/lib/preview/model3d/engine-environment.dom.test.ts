import { BoxGeometry, Group, Mesh, MeshStandardMaterial } from 'three';
import type { Scene, WebGLRenderer } from 'three';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createEngine } from './engine.ts';

/*
 * A glTF without its own material is a metal (metalness 1), which shows black
 * where the lights do not reach unless the scene has an environment to
 * reflect. The environment is made for a glTF, handed to the scene, and given
 * back when the view closes.
 */

// The generator needs WebGL: the test gives one that makes a texture and counts what is freed.
const made = vi.hoisted(() => ({
	fail: false,
	targets: [] as { texture: object; dispose: () => void }[],
	generators: [] as { dispose: () => void }[]
}));
vi.mock('three', async (importOriginal) => {
	const three = await importOriginal<typeof import('three')>();
	return {
		...three,
		PMREMGenerator: class {
			dispose = vi.fn();
			constructor() {
				made.generators.push(this);
			}
			fromScene() {
				if (made.fail) throw new Error('no float textures');
				const target = { texture: { name: 'environment' }, dispose: vi.fn() };
				made.targets.push(target);
				return target;
			}
		}
	};
});

const loader = vi.hoisted(() => ({ scene: null as unknown }));
vi.mock('three/examples/jsm/loaders/GLTFLoader.js', () => ({
	GLTFLoader: class {
		async parseAsync() {
			return { scene: loader.scene };
		}
	}
}));

function metalCube() {
	const group = new Group();
	group.add(new Mesh(new BoxGeometry(2, 2, 2), new MeshStandardMaterial({ metalness: 1 })));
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
	// The scene the renderer was given at the last picture.
	return { engine, scene: () => scenes.at(-1)! };
}

const TRIANGLE: [Float32Array, Uint32Array] = [
	new Float32Array([0, 0, 0, 1, 0, 0, 0, 1, 0]),
	new Uint32Array([0, 1, 2])
];

beforeEach(() => {
	vi.stubGlobal('requestAnimationFrame', (f: () => void) => {
		f();
		return 0;
	});
	vi.stubGlobal('cancelAnimationFrame', () => {});
	loader.scene = metalCube();
});

afterEach(() => {
	vi.unstubAllGlobals();
	made.fail = false;
	made.targets = [];
	made.generators = [];
});

describe('the light a glTF reflects', () => {
	it('gives the scene an environment once a glTF is shown', async () => {
		const { engine, scene } = rig();
		engine.resize(400, 300);
		await engine.showGltf(new ArrayBuffer(8), null);
		expect(made.targets).toHaveLength(1);
		expect(scene().environment).toBe(made.targets[0].texture);
	});

	it('makes it once for the glTFs of one view, and frees the generator at once', async () => {
		const { engine } = rig();
		await engine.showGltf(new ArrayBuffer(8), null);
		loader.scene = metalCube();
		await engine.showGltf(new ArrayBuffer(8), null);
		expect(made.targets).toHaveLength(1);
		expect(made.generators).toHaveLength(1);
		expect(made.generators[0].dispose).toHaveBeenCalledOnce();
		expect(made.targets[0].dispose).not.toHaveBeenCalled();
	});

	it('leaves an STL, an OBJ or a 3MF as it was: no environment', () => {
		const { engine, scene } = rig();
		engine.showMesh(...TRIANGLE);
		expect(made.targets).toHaveLength(0);
		expect(scene().environment).toBeNull();
	});

	it('takes it away again from a mesh shown after a glTF', async () => {
		const { engine, scene } = rig();
		await engine.showGltf(new ArrayBuffer(8), null);
		engine.showMesh(...TRIANGLE);
		expect(scene().environment).toBeNull();
	});

	it('frees the environment when the view closes', async () => {
		const { engine, scene } = rig();
		await engine.showGltf(new ArrayBuffer(8), null);
		const [target] = made.targets;
		const shown = scene();
		expect(target.dispose).not.toHaveBeenCalled();
		engine.dispose();
		expect(target.dispose).toHaveBeenCalledOnce();
		expect(shown.environment).toBeNull();
		engine.dispose();
		expect(target.dispose).toHaveBeenCalledOnce();
	});

	it('makes none for a view closed before its glTF arrived', async () => {
		const { engine } = rig();
		const shown = engine.showGltf(new ArrayBuffer(8), null);
		engine.dispose();
		await expect(shown).rejects.toMatchObject({ name: 'AbortError' });
		expect(made.targets).toHaveLength(0);
	});

	it('still shows the model when the renderer cannot make the environment', async () => {
		made.fail = true;
		const { engine, scene } = rig();
		engine.resize(400, 300);
		const shown = await engine.showGltf(new ArrayBuffer(8), null);
		expect(shown.triangles).toBe(12);
		expect(scene().environment).toBeNull();
		expect(made.generators[0].dispose).toHaveBeenCalledOnce();
		engine.dispose();
	});
});
