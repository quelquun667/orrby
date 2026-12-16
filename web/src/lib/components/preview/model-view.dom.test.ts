import { flushSync, mount, unmount } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { model_needs_files, model_unreadable } from '#lib/paraglide/messages.js';
import { cube, objText } from '#lib/preview/model3d/fixtures.ts';
import { loadMtlColours, paintOf } from '#lib/preview/model3d/mtl.ts';
import { readMesh } from '#lib/preview/model3d/read.ts';
import ModelView from './ModelView.svelte';

/*
 * The 3D view without WebGL: the engine is a fake (jsdom has no WebGL), the
 * reading is the worker's own function. What is checked here is the page's
 * part: the keys it takes (so the viewer's arrows do not change the file),
 * what it frees, and what it does not fetch.
 */
const engine = {
	showMesh: vi.fn(() => ({
		box: { min: [-1, -1, -1], max: [1, 1, 1] },
		triangles: 12,
		missing: 0
	})),
	showGltf: vi.fn(),
	reset: vi.fn(),
	rotate: vi.fn(),
	pan: vi.fn(),
	zoom: vi.fn(),
	resize: vi.fn(),
	dispose: vi.fn()
};

// What the page gave the engine, to lose the context from a test.
let options: { onContextLost: () => void } | null = null;
class MissingParts extends Error {}

vi.mock('#lib/preview/model3d/load.ts', () => ({
	loadModelViewer: async () => ({
		createEngine: (_canvas: HTMLCanvasElement, given: { onContextLost: () => void }) => {
			options = given;
			return engine;
		},
		readInWorker: async (request: Parameters<typeof readMesh>[0]) => readMesh(request),
		loadMtlColours,
		paintOf,
		isGlb: () => false,
		checkGltfBytes: () => ({ triangles: 0 }),
		MeshError: class extends Error {},
		MissingParts
	})
}));

let mounted: object[] = [];
const fetches = vi.fn(async () => new Response(objText(cube(2)).slice()));

beforeEach(() => {
	vi.stubGlobal('fetch', fetches);
	for (const fn of Object.values(engine)) fn.mockClear();
	fetches.mockClear();
});

afterEach(() => {
	for (const component of mounted) void unmount(component);
	mounted = [];
	document.body.innerHTML = '';
	vi.unstubAllGlobals();
});

function show(
	props: Partial<{
		name: string;
		mime: string;
		size: number;
		related: ((path: string) => string) | null;
	}> = {}
) {
	const component = mount(ModelView, {
		target: document.body,
		props: {
			name: props.name ?? 'part.obj',
			mime: props.mime ?? 'model/obj',
			size: props.size ?? 300,
			contentUrl: '/api/v1/nodes/n1/content',
			relatedUrl: props.related ?? null,
			downloadUrl: '/api/v1/nodes/n1/download'
		}
	});
	mounted.push(component);
	return component;
}

async function ready() {
	await vi.waitFor(() => {
		flushSync();
		expect(
			document.querySelector('#' + CSS.escape(canvas().getAttribute('aria-describedby')!))
				?.textContent
		).toContain('12');
	});
}

const canvas = () => document.querySelector('canvas')!;

describe('the colours of an OBJ (#56)', () => {
	const obj = `mtllib part.mtl\nv 0 0 0\nv 1 0 0\nv 0 1 0\nv 1 1 0\nusemtl red\nf 1 2 3\nusemtl blue\nf 2 4 3\n`;
	const mtl = 'newmtl red\nKd 1 0 0\nnewmtl blue\nKd 0 0 1\n';
	const answers = (files: Record<string, string>) =>
		vi.fn(async (url: string | URL | Request) => {
			const asked = String(url);
			if (asked.includes('/related')) {
				const path = decodeURIComponent(asked.split('path=')[1]);
				return path in files
					? new Response(files[path])
					: new Response('{}', { status: 404 });
			}
			return new Response(new TextEncoder().encode(obj));
		});
	const related = (path: string) => `/related?path=${encodeURIComponent(path)}`;

	it('gives the engine the Kd of each material, read from next to the model', async () => {
		const fetcher = answers({ 'part.mtl': mtl });
		vi.stubGlobal('fetch', fetcher);
		show({ related });
		await ready();
		expect(engine.showMesh).toHaveBeenCalledWith(expect.anything(), expect.anything(), [
			{ start: 0, count: 3, rgb: [1, 0, 0] },
			{ start: 3, count: 3, rgb: [0, 0, 1] }
		]);
		expect(fetcher).toHaveBeenCalledTimes(2);
	});

	it('a .mtl that is not there: the neutral colour, no error shown', async () => {
		vi.stubGlobal('fetch', answers({}));
		show({ related });
		await ready();
		expect(engine.showMesh).toHaveBeenCalledWith(expect.anything(), expect.anything(), [
			{ start: 0, count: 3, rgb: null },
			{ start: 3, count: 3, rgb: null }
		]);
		expect(document.querySelector('[role="alert"]')).toBeNull();
	});

	it('where there is no route to related files, nothing more is fetched', async () => {
		const fetcher = answers({ 'part.mtl': mtl });
		vi.stubGlobal('fetch', fetcher);
		show({ related: null });
		await ready();
		expect(engine.showMesh).toHaveBeenCalledWith(
			expect.anything(),
			expect.anything(),
			undefined
		);
		expect(fetcher).toHaveBeenCalledOnce();
	});
});

describe('ModelView', () => {
	it('shows the size line in the file axes, read by the worker function', async () => {
		show();
		await ready();
		expect(engine.showMesh).toHaveBeenCalledOnce();
		expect(canvas().getAttribute('role')).toBe('img');
		expect(canvas().getAttribute('tabindex')).toBe('0');
		expect(canvas().getAttribute('aria-label')).toContain('part.obj');
	});

	it('takes the arrows on the view, so the viewer does not change the file', async () => {
		show();
		await ready();
		// What Viewer.svelte does: it ignores a key already handled.
		const stepped = vi.fn();
		document.body.addEventListener('keydown', (event) => {
			if (!event.defaultPrevented && event.key === 'ArrowRight') stepped();
		});
		const right = new KeyboardEvent('keydown', {
			key: 'ArrowRight',
			bubbles: true,
			cancelable: true
		});
		canvas().dispatchEvent(right);
		expect(right.defaultPrevented).toBe(true);
		expect(engine.rotate).toHaveBeenCalledOnce();
		expect(stepped).not.toHaveBeenCalled();
		canvas().dispatchEvent(
			new KeyboardEvent('keydown', { key: '0', bubbles: true, cancelable: true })
		);
		expect(engine.reset).toHaveBeenCalledOnce();
		// A key the view does not take goes on to the viewer.
		const escape = new KeyboardEvent('keydown', {
			key: 'Escape',
			bubbles: true,
			cancelable: true
		});
		canvas().dispatchEvent(escape);
		expect(escape.defaultPrevented).toBe(false);
	});

	it('frees the engine when the view closes', async () => {
		const component = show();
		await ready();
		void unmount(component);
		mounted = [];
		expect(engine.dispose).toHaveBeenCalledOnce();
	});

	it('offers the download of a model too big for the device, without fetching it', async () => {
		show({ size: 250 * 2 ** 20 });
		await vi.waitFor(() => {
			flushSync();
			expect(document.querySelector('[role="alert"]')).not.toBeNull();
		});
		expect(fetches).not.toHaveBeenCalled();
		expect(document.querySelector('a[download]')?.getAttribute('href')).toBe(
			'/api/v1/nodes/n1/download'
		);
	});

	it('says why a file cannot be read', async () => {
		fetches.mockImplementationOnce(async () => new Response('not a model'));
		show();
		await vi.waitFor(() => {
			flushSync();
			expect(document.querySelector('[role="alert"]')).not.toBeNull();
		});
		expect(engine.showMesh).not.toHaveBeenCalled();
	});

	it('keeps the size line on a wrapping block, not cut with an ellipsis', async () => {
		show();
		await ready();
		const line = document.getElementById(canvas().getAttribute('aria-describedby')!)!;
		expect(line.classList.contains('truncate')).toBe(false);
		expect(line.classList.contains('leading-snug')).toBe(true);
	});

	it('says the files are missing, with the download, when a glTF cannot be read for lack of them', async () => {
		engine.showGltf.mockRejectedValueOnce(new MissingParts('missing files'));
		fetches.mockImplementationOnce(async () => new Response('{"asset":{"version":"2.0"}}'));
		show({ name: 'model.gltf', mime: 'model/gltf+json' });
		await vi.waitFor(() => {
			flushSync();
			expect(document.querySelector('[role="alert"]')).not.toBeNull();
		});
		const alert = document.querySelector('[role="alert"]')!;
		expect(alert.textContent).toContain(model_needs_files());
		expect(alert.textContent).not.toContain(model_unreadable());
		expect(document.querySelector('a[download]')?.getAttribute('href')).toBe(
			'/api/v1/nodes/n1/download'
		);
	});

	it('keeps "the view stopped" when the context is lost while the model is read', async () => {
		engine.showMesh.mockImplementationOnce(() => {
			options!.onContextLost();
			return { box: { min: [-1, -1, -1], max: [1, 1, 1] }, triangles: 12, missing: 0 };
		});
		show();
		await vi.waitFor(() => {
			flushSync();
			expect(document.querySelector('[role="alert"]')).not.toBeNull();
		});
		// Let the end of the reading run: it must not put the view back to "ready".
		await new Promise((resolve) => setTimeout(resolve, 20));
		flushSync();
		expect(document.querySelector('[role="alert"]')).not.toBeNull();
		expect(document.querySelector('canvas')!.classList.contains('invisible')).toBe(true);
		expect(document.querySelector('[role="alert"] button')).not.toBeNull();
	});
});
