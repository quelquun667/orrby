import type { PerspectiveCamera, Scene, WebGLRenderer } from 'three';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { createEngine } from './engine.ts';

function fake() {
	const seen: { camera: PerspectiveCamera }[] = [];
	const renderer = {
		setPixelRatio() {},
		setClearColor() {},
		setSize() {},
		render(_s: Scene, camera: PerspectiveCamera) {
			seen.push({ camera });
		},
		dispose() {},
		forceContextLoss() {}
	} as unknown as WebGLRenderer;
	return { renderer, seen };
}

// a cube of side 2 centred on the origin
const P = new Float32Array([
	-1, -1, -1, 1, -1, -1, 1, 1, -1, -1, 1, -1, -1, -1, 1, 1, -1, 1, 1, 1, 1, -1, 1, 1
]);
const I = new Uint32Array([
	0, 1, 2, 0, 2, 3, 4, 5, 6, 4, 6, 7, 0, 1, 5, 0, 5, 4, 2, 3, 7, 2, 7, 6, 1, 2, 6, 1, 6, 5, 0, 3,
	7, 0, 7, 4
]);

describe('near and far while zooming (REV)', () => {
	afterEach(() => vi.unstubAllGlobals());
	for (const [w, h, label] of [
		[390, 700, 'phone portrait'],
		[1200, 700, 'desktop']
	] as const) {
		it(`keeps the model between near and far at every zoom: ${label}`, () => {
			vi.stubGlobal('requestAnimationFrame', (f: () => void) => {
				f();
				return 0;
			});
			vi.stubGlobal('cancelAnimationFrame', () => {});
			const { renderer, seen } = fake();
			const canvas = document.createElement('canvas');
			const engine = createEngine(canvas, { onContextLost() {}, renderer: () => renderer });
			engine.resize(w, h);
			engine.showMesh(P, I);
			const bad: string[] = [];
			const steps = [1.25, 1.25, 1.25, 1.25, 1.25, 1.25, 1.25, 1.25, ...Array(24).fill(0.8)];
			for (const f of steps) {
				engine.zoom(f);
				const c = seen.at(-1)!.camera;
				const d = c.position.length(); // the centre is the origin
				const nearest = d - Math.sqrt(3);
				const farthest = d + Math.sqrt(3);
				// the model's bounding sphere must not be wholly clipped
				if (farthest < c.near || nearest > c.far)
					bad.push(`d=${d.toFixed(2)} near=${c.near.toFixed(2)} far=${c.far.toFixed(2)}`);
			}
			expect(bad).toEqual([]);
		});
	}
});
