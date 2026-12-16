import {
	Box3,
	Color,
	BufferAttribute,
	BufferGeometry,
	DirectionalLight,
	DoubleSide,
	HemisphereLight,
	LoadingManager,
	Mesh,
	MeshStandardMaterial,
	Object3D,
	PerspectiveCamera,
	Scene,
	SRGBColorSpace,
	Texture,
	WebGLRenderer,
	type Material
} from 'three';
import { OrbitControls } from 'three/examples/jsm/controls/OrbitControls.js';
import { GLTFLoader } from 'three/examples/jsm/loaders/GLTFLoader.js';
import { fitView, meshBounds, type Box } from './frame.ts';
import type { WorkerRequest, WorkerResponse } from './read.ts';
import type { Paint } from './mtl.ts';
import { createUrlModifier } from './url.ts';

// What the view needs besides the engine, kept in this lazy chunk.
export { checkGltfBytes, isGlb } from './gltf-check.ts';
export { MeshError } from './mesh.ts';
export { loadMtlColours, paintOf } from './mtl.ts';

/*
 * The 3D view itself: three.js, its orbit controls and its glTF loader. This
 * module is the lazy chunk (see load.ts): nothing of it is fetched until a 3D
 * file is opened. It draws only when something changed (a gesture, a resize),
 * never in a loop, and gives back every resource when it is disposed.
 */

/** `--primary`, the colour of a model without its own materials (as the thumbnails). */
const MODEL_COLOUR = 0x0e7490;
/** `--muted`, the panel behind the model. */
const PANEL_COLOUR = 0xeef1f5;
const FOV = 35;
/** Without an environment, a metal only gets the direct light, and its facets in the shade are black. */
const MAX_METALNESS = 0.4;

/** The browser gave no WebGL context. */
export class NoWebGL extends Error {}

/** A glTF that names files the view could not get (not shared, not found, or refused). */
export class MissingParts extends Error {}

/** As long as the server's own reading of a model (its 30 s `Timeout`). */
export const WORKER_TIMEOUT_MS = 30_000;

/**
 * Reads an STL, OBJ or 3MF in a worker of its own, ended when done, when `signal`
 * aborts or after `timeout` ms: a file that keeps the worker busy is "too large".
 */
export function readInWorker(
	request: WorkerRequest,
	signal: AbortSignal,
	timeout: number = WORKER_TIMEOUT_MS
): Promise<WorkerResponse> {
	return new Promise((resolve, reject) => {
		const worker = new Worker(new URL('./mesh.worker.ts', import.meta.url), { type: 'module' });
		const done = () => {
			signal.removeEventListener('abort', stop);
			clearTimeout(timer);
			worker.terminate();
		};
		const stop = () => {
			done();
			reject(new DOMException('aborted', 'AbortError'));
		};
		const timer = setTimeout(() => {
			done();
			resolve({ error: 'too_large' });
		}, timeout);
		signal.addEventListener('abort', stop, { once: true });
		worker.onmessage = (event: MessageEvent<WorkerResponse>) => {
			done();
			resolve(event.data);
		};
		worker.onerror = () => {
			done();
			resolve({ error: 'corrupt' });
		};
		worker.postMessage(request, [request.bytes]);
	});
}

/** Frees the geometries, materials and textures under `root`. */
export function disposeObject(root: Object3D): void {
	root.traverse((object) => {
		const mesh = object as Mesh;
		if (!mesh.isMesh && !(object as { geometry?: unknown }).geometry) return;
		mesh.geometry?.dispose();
		const materials: Material[] = Array.isArray(mesh.material)
			? mesh.material
			: mesh.material
				? [mesh.material]
				: [];
		for (const material of materials) {
			for (const value of Object.values(material)) {
				if (value instanceof Texture) {
					const data = value.source?.data as { close?: () => void } | undefined;
					data?.close?.();
					value.dispose();
				}
			}
			material.dispose();
		}
	});
}

/**
 * glTF says a material without values is a metal (metalness 1), and the view has no
 * environment for a metal to reflect: lowers the metalness of the materials that
 * have no map of their own. A material already below the limit is left alone.
 */
function capMetalness(root: Object3D): void {
	root.traverse((object) => {
		const mesh = object as Mesh;
		if (!mesh.isMesh) return;
		const materials = Array.isArray(mesh.material) ? mesh.material : [mesh.material];
		for (const material of materials) {
			const standard = material as MeshStandardMaterial;
			if (standard.isMeshStandardMaterial && !standard.envMap)
				standard.metalness = Math.min(standard.metalness, MAX_METALNESS);
		}
	});
}

export interface ShownModel {
	/** The box in the view's axes (Y up). */
	box: Box;
	triangles: number;
	/** Files of a glTF that were refused or not found. */
	missing: number;
}

export interface ModelEngine {
	/** `paint`: the colours of an OBJ's materials (#56); the triangles left out of it keep the neutral colour. */
	showMesh(positions: Float32Array, indices: Uint32Array, paint?: Paint[]): ShownModel;
	showGltf(bytes: ArrayBuffer, related: ((path: string) => string) | null): Promise<ShownModel>;
	reset(): void;
	rotate(left: number, up: number): void;
	pan(x: number, y: number): void;
	zoom(factor: number): void;
	resize(width: number, height: number): void;
	dispose(): void;
}

export interface EngineOptions {
	onContextLost: () => void;
	/** Builds the renderer; the tests give one that needs no WebGL. */
	renderer?: (canvas: HTMLCanvasElement) => WebGLRenderer;
}

function webglRenderer(canvas: HTMLCanvasElement): WebGLRenderer {
	try {
		return new WebGLRenderer({ canvas, antialias: true, powerPreference: 'low-power' });
	} catch {
		throw new NoWebGL('no WebGL');
	}
}

export function createEngine(canvas: HTMLCanvasElement, options: EngineOptions): ModelEngine {
	const renderer = (options.renderer ?? webglRenderer)(canvas);
	renderer.setPixelRatio(Math.min(globalThis.devicePixelRatio || 1, 2));
	renderer.setClearColor(PANEL_COLOUR, 1);

	const scene = new Scene();
	const camera = new PerspectiveCamera(FOV, 1, 0.01, 1000);
	scene.add(camera);
	// Neutral light that follows the camera: from the top left, as the thumbnails.
	scene.add(new HemisphereLight(0xffffff, 0x8a94a6, 1.6));
	const sun = new DirectionalLight(0xffffff, 2.2);
	sun.position.set(-0.4, 0.8, 0.6);
	sun.target.position.set(0, 0, -1);
	camera.add(sun, sun.target);

	const controls = new OrbitControls(camera, canvas);
	// No inertia: it would need a loop of frames after each gesture (and it moves for
	// people who asked for less motion).
	controls.enableDamping = false;
	controls.screenSpacePanning = true;

	let model: Object3D | null = null;
	let framed: Box | null = null;
	let frame = 0;
	let disposed = false;
	let revoke: () => void = () => {};

	// near and far follow the zoom: the ones set by reset() cut the model off once a pinch,
	// a zoom button or the wheel moves the camera (phone: 1.6x out or 2x in, and it is gone).
	function clip() {
		if (!framed) return;
		const [lo, hi] = [framed.min, framed.max];
		const radius = Math.max(Math.hypot(hi[0] - lo[0], hi[1] - lo[1], hi[2] - lo[2]) / 2, 1e-6);
		const distance = Math.hypot(
			camera.position.x - (lo[0] + hi[0]) / 2,
			camera.position.y - (lo[1] + hi[1]) / 2,
			camera.position.z - (lo[2] + hi[2]) / 2
		);
		const near = Math.max((distance - radius) * 0.9, radius / 1000);
		const far = distance + radius * 1.1;
		if (near === camera.near && far === camera.far) return;
		camera.near = near;
		camera.far = far;
		camera.updateProjectionMatrix();
	}

	const draw = () => {
		frame = 0;
		if (disposed) return;
		clip();
		renderer.render(scene, camera);
	};
	const request = () => {
		if (!frame && !disposed) frame = requestAnimationFrame(draw);
	};
	controls.addEventListener('change', request);

	const lost = (event: Event) => {
		event.preventDefault();
		if (!disposed) options.onContextLost();
	};
	canvas.addEventListener('webglcontextlost', lost);

	function place(object: Object3D, box: Box) {
		if (disposed) {
			// A glTF that finished after the view closed: nothing owns it any more.
			disposeObject(object);
			return;
		}
		if (model) {
			scene.remove(model);
			disposeObject(model);
		}
		model = object;
		framed = box;
		scene.add(object);
		reset();
	}

	function reset() {
		if (!framed) return;
		const start = fitView(framed, FOV, camera.aspect);
		if (!start) return;
		camera.near = start.near;
		camera.far = start.far;
		camera.position.set(...start.position);
		camera.updateProjectionMatrix();
		controls.target.set(...start.target);
		const distance = camera.position.distanceTo(controls.target);
		controls.minDistance = distance / 100;
		controls.maxDistance = distance * 20;
		controls.update();
		request();
	}

	return {
		showMesh(positions, indices, paint) {
			const box = meshBounds(positions, indices);
			if (!box) throw new Error('no finite triangle');
			const geometry = new BufferGeometry();
			geometry.setAttribute('position', new BufferAttribute(positions, 3));
			geometry.setIndex(new BufferAttribute(indices, 1));
			const standard = (color: Color | number) =>
				new MeshStandardMaterial({
					color,
					flatShading: true,
					side: DoubleSide,
					roughness: 0.65,
					metalness: 0
				});
			const neutral = standard(MODEL_COLOUR);
			let material: MeshStandardMaterial | MeshStandardMaterial[] = neutral;
			if (paint?.some((p) => p.rgb)) {
				// One material per colour (0 is the neutral one), a group per run of triangles.
				const list = [neutral];
				const byColour = new Map<string, number>();
				let at = 0;
				const add = (start: number, count: number, slot: number) => {
					if (count <= 0) return;
					const last = geometry.groups.at(-1);
					if (last && last.materialIndex === slot && last.start + last.count === start)
						last.count += count;
					else geometry.addGroup(start, count, slot);
				};
				for (const range of paint) {
					add(at, range.start - at, 0);
					let slot = 0;
					if (range.rgb) {
						const key = range.rgb.join(',');
						let known = byColour.get(key);
						if (known === undefined) {
							known =
								list.push(
									standard(new Color().setRGB(...range.rgb, SRGBColorSpace))
								) - 1;
							byColour.set(key, known);
						}
						slot = known;
					}
					add(range.start, range.count, slot);
					at = range.start + range.count;
				}
				add(at, indices.length - at, 0);
				material = list;
			}
			place(new Mesh(geometry, material), box);
			return { box, triangles: indices.length / 3, missing: 0 };
		},

		async showGltf(bytes, related) {
			const manager = new LoadingManager();
			const urls = createUrlModifier(related);
			revoke();
			revoke = urls.revoke;
			let failed = 0;
			manager.setURLModifier(urls.modify);
			manager.onError = () => failed++;
			let gltf;
			try {
				gltf = await new GLTFLoader(manager).parseAsync(bytes, '');
			} catch (error) {
				// A buffer or a picture that is not there is not a corrupt file.
				if (!disposed && urls.refused() + failed > 0)
					throw new MissingParts('missing files');
				throw error;
			}
			const root = gltf.scene;
			if (disposed) {
				disposeObject(root);
				throw new DOMException('closed', 'AbortError');
			}
			const box3 = new Box3().setFromObject(root);
			if (box3.isEmpty()) {
				disposeObject(root);
				throw new Error('empty scene');
			}
			let triangles = 0;
			root.traverse((object) => {
				const mesh = object as Mesh;
				if (!mesh.isMesh) return;
				const geometry = mesh.geometry;
				triangles +=
					(geometry.index?.count ?? geometry.attributes.position?.count ?? 0) / 3;
			});
			const box: Box = { min: box3.min.toArray(), max: box3.max.toArray() };
			capMetalness(root);
			place(root, box);
			return { box, triangles: Math.floor(triangles), missing: urls.refused() + failed };
		},

		reset,
		rotate(left, up) {
			controls.rotateLeft(left);
			controls.rotateUp(up);
			controls.update();
		},
		pan(x, y) {
			controls.pan(x, y);
			controls.update();
		},
		zoom(factor) {
			// dollyOut divides the distance by its scale: a factor above 1 comes closer.
			controls.dollyOut(factor);
			controls.update();
		},
		resize(width, height) {
			if (width <= 0 || height <= 0) return;
			renderer.setSize(width, height, false);
			camera.aspect = width / height;
			camera.updateProjectionMatrix();
			request();
		},
		dispose() {
			if (disposed) return;
			disposed = true;
			cancelAnimationFrame(frame);
			controls.removeEventListener('change', request);
			controls.dispose();
			if (model) {
				scene.remove(model);
				disposeObject(model);
				model = null;
			}
			revoke();
			canvas.removeEventListener('webglcontextlost', lost);
			renderer.dispose();
			// Browsers keep only about 16 contexts: give this one back now, not at collection.
			renderer.forceContextLoss();
		}
	};
}
