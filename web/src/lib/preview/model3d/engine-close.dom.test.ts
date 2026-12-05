import { BoxGeometry, BufferGeometry, Group, LoadingManager, Mesh, MeshBasicMaterial } from 'three';
import type { WebGLRenderer } from 'three';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { createEngine, MissingParts, readInWorker, WORKER_TIMEOUT_MS } from './engine.ts';
import { createUrlModifier, REFUSED_URL } from './url.ts';

/*
 * What the view gives back when it closes in the middle of a load, what it
 * says of a glTF whose files are not there, and the time a worker may take.
 */

// The loader is replaced by one the test settles: what it does with the manager is the real part.
const loader = vi.hoisted(() => ({
	run: null as null | ((manager: LoadingManager) => Promise<unknown>),
	managers: [] as LoadingManager[]
}));
vi.mock('three/examples/jsm/loaders/GLTFLoader.js', () => ({
	GLTFLoader: class {
		constructor(private manager: LoadingManager) {}
		parseAsync() {
			loader.managers.push(this.manager);
			return loader.run!(this.manager);
		}
	}
}));

function engineOf() {
	const renderer = {
		setPixelRatio() {},
		setClearColor() {},
		setSize() {},
		render() {},
		dispose() {},
		forceContextLoss() {}
	} as unknown as WebGLRenderer;
	return createEngine(document.createElement('canvas'), {
		onContextLost() {},
		renderer: () => renderer
	});
}

function scene() {
	const geometry = new BoxGeometry(2, 2, 2);
	const material = new MeshBasicMaterial();
	const spies = {
		geometry: vi.spyOn(geometry, 'dispose'),
		material: vi.spyOn(material, 'dispose')
	};
	const group = new Group();
	group.add(new Mesh(geometry, material));
	return { scene: group, spies };
}

afterEach(() => {
	vi.unstubAllGlobals();
	vi.useRealTimers();
	loader.run = null;
	loader.managers = [];
});

describe('closing the view while a glTF is read', () => {
	it('frees the scene that arrives after dispose, and shows nothing', async () => {
		const { scene: root, spies } = scene();
		let settle!: (value: unknown) => void;
		loader.run = () => new Promise((resolve) => (settle = resolve));
		const engine = engineOf();
		const shown = engine.showGltf(new ArrayBuffer(8), null);
		engine.dispose();
		settle({ scene: root });
		await expect(shown).rejects.toMatchObject({ name: 'AbortError' });
		expect(spies.geometry).toHaveBeenCalled();
		expect(spies.material).toHaveBeenCalled();
	});

	it('keeps nothing of a mesh placed after dispose', () => {
		const dispose = vi.spyOn(BufferGeometry.prototype, 'dispose');
		const engine = engineOf();
		engine.dispose();
		engine.showMesh(new Float32Array([0, 0, 0, 1, 0, 0, 0, 1, 0]), new Uint32Array([0, 1, 2]));
		expect(dispose).toHaveBeenCalled();
		dispose.mockRestore();
	});

	it('makes no blob: URL after revoke', () => {
		const create = vi.fn(() => 'blob:made');
		const revoke = vi.fn();
		vi.stubGlobal(
			'URL',
			Object.assign(URL, { createObjectURL: create, revokeObjectURL: revoke })
		);
		const urls = createUrlModifier(null);
		const uri = 'data:text/plain;base64,AAAA';
		expect(urls.modify(uri)).toBe('blob:made');
		urls.revoke();
		expect(revoke).toHaveBeenCalledWith('blob:made');
		expect(urls.modify(uri)).toBe(REFUSED_URL);
		expect(create).toHaveBeenCalledOnce();
	});
});

describe('a glTF whose files are not there', () => {
	it('is "missing files" when a related file was refused', async () => {
		loader.run = async (manager) => {
			// The buffer next to the model, with no link to fetch it from.
			manager.resolveURL('model.bin');
			throw new Error('Failed to load buffer');
		};
		await expect(engineOf().showGltf(new ArrayBuffer(8), null)).rejects.toBeInstanceOf(
			MissingParts
		);
	});

	it('is "missing files" when the server did not give a related file', async () => {
		loader.run = async (manager) => {
			manager.onError?.('/related/model.bin');
			throw new Error('Failed to load buffer');
		};
		await expect(
			engineOf().showGltf(new ArrayBuffer(8), (path) => path)
		).rejects.toBeInstanceOf(MissingParts);
	});

	it('stays a corrupt file when nothing was missing', async () => {
		loader.run = async () => {
			throw new Error('Unexpected token');
		};
		const error = await engineOf()
			.showGltf(new ArrayBuffer(8), null)
			.catch((e: unknown) => e);
		expect(error).not.toBeInstanceOf(MissingParts);
		expect((error as Error).message).toBe('Unexpected token');
	});
});

describe('the time a worker may take', () => {
	function stubWorker() {
		const terminate = vi.fn();
		vi.stubGlobal(
			'Worker',
			class {
				onmessage: ((event: unknown) => void) | null = null;
				onerror: (() => void) | null = null;
				terminate = terminate;
				postMessage() {}
			}
		);
		return terminate;
	}
	const request = () => ({
		format: 'stl' as const,
		bytes: new ArrayBuffer(8),
		limits: { maxBytes: 1, maxTriangles: 1, maxVertices: 1 } as never
	});

	it('ends after 30 s: the worker is stopped and the file counts as too large', async () => {
		vi.useFakeTimers();
		const terminate = stubWorker();
		let answer: unknown = 'pending';
		void readInWorker(request(), new AbortController().signal).then((a) => (answer = a));
		await vi.advanceTimersByTimeAsync(WORKER_TIMEOUT_MS - 1);
		expect(answer).toBe('pending');
		expect(terminate).not.toHaveBeenCalled();
		await vi.advanceTimersByTimeAsync(1);
		expect(answer).toEqual({ error: 'too_large' });
		expect(terminate).toHaveBeenCalledOnce();
		expect(WORKER_TIMEOUT_MS).toBe(30_000);
	});

	it('does not wait for the delay once the worker answered or the view closed', async () => {
		vi.useFakeTimers();
		stubWorker();
		const controller = new AbortController();
		const aborted = readInWorker(request(), controller.signal);
		controller.abort();
		await expect(aborted).rejects.toMatchObject({ name: 'AbortError' });
		expect(vi.getTimerCount()).toBe(0);
	});
});
