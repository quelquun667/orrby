import { Mesh, MeshStandardMaterial, type Scene, type WebGLRenderer } from 'three';
import { describe, expect, it } from 'vitest';
import { createEngine } from './engine.ts';

/*
 * The colours of an OBJ (#56) reach the graphics card as one material per
 * colour and a group of triangles per run; what the .mtl does not colour keeps
 * the neutral colour of the view, and a model without colours is one material.
 */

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
	engine.resize(100, 100);
	return {
		engine,
		meshOf: () => {
			let found: Mesh | undefined;
			scenes.at(-1)?.traverse((o) => (o as Mesh).isMesh && (found = o as Mesh));
			return found!;
		}
	};
}

// Four triangles on five vertices.
const positions = new Float32Array([0, 0, 0, 1, 0, 0, 0, 1, 0, 1, 1, 0, 0, 0, 1]);
const indices = new Uint32Array([0, 1, 2, 1, 3, 2, 0, 3, 2, 0, 1, 4]);
const hex = (m: unknown) => (m as MeshStandardMaterial).color.getHexString();
const wait = () => new Promise((r) => requestAnimationFrame(() => r(null)));

describe('showMesh with colours', () => {
	it('a material per colour, a group per run, the neutral colour for the rest', async () => {
		const { engine, meshOf } = rig();
		engine.showMesh(positions, indices, [
			{ start: 3, count: 3, rgb: [1, 0, 0] },
			{ start: 6, count: 3, rgb: null },
			{ start: 9, count: 3, rgb: [1, 0, 0] }
		]);
		await wait();
		const mesh = meshOf();
		const materials = mesh.material as MeshStandardMaterial[];
		expect(materials).toHaveLength(2);
		expect(hex(materials[0])).toBe('0e7490');
		expect(hex(materials[1])).toBe('ff0000');
		expect(mesh.geometry.groups).toEqual([
			{ start: 0, count: 3, materialIndex: 0 },
			{ start: 3, count: 3, materialIndex: 1 },
			{ start: 6, count: 3, materialIndex: 0 },
			{ start: 9, count: 3, materialIndex: 1 }
		]);
		engine.dispose();
	});

	it('two colours: two coloured materials; the groups cover every index once', async () => {
		const { engine, meshOf } = rig();
		engine.showMesh(positions, indices, [
			{ start: 0, count: 6, rgb: [0, 0, 1] },
			{ start: 6, count: 6, rgb: [0, 1, 0] }
		]);
		await wait();
		const mesh = meshOf();
		expect(mesh.material as MeshStandardMaterial[]).toHaveLength(3);
		const covered = mesh.geometry.groups.reduce((n, g) => n + g.count, 0);
		expect(covered).toBe(indices.length);
		engine.dispose();
	});

	it('no paint, or no colour in it: one neutral material, as before', async () => {
		const { engine, meshOf } = rig();
		engine.showMesh(positions, indices);
		await wait();
		expect(Array.isArray(meshOf().material)).toBe(false);
		expect(hex(meshOf().material)).toBe('0e7490');
		engine.showMesh(positions, indices, [{ start: 0, count: 12, rgb: null }]);
		await wait();
		expect(Array.isArray(meshOf().material)).toBe(false);
		engine.dispose();
	});
});
