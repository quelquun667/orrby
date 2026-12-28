import { spawnSync } from 'node:child_process';
import {
	existsSync,
	mkdirSync,
	mkdtempSync,
	readdirSync,
	readFileSync,
	rmSync,
	writeFileSync
} from 'node:fs';
import { tmpdir } from 'node:os';
import { gzipSync } from 'node:zlib';
import { dirname, join, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, describe, expect, it } from 'vitest';
import {
	BUDGET_BYTES,
	IDLE_BUDGET_BYTES,
	IDLE_IMPORTS,
	LAZY_BUDGETS,
	closure,
	gzipSize,
	measure,
	measureLazy,
	measureSplit,
	parseRoutes,
	report,
	startKeys
	// @ts-expect-error plain JavaScript module, not part of the type-checked sources
} from './js-budget.mjs';

const script = fileURLToPath(new URL('./js-budget.mjs', import.meta.url));

// The shape of .svelte-kit/generated/build/client-optimized/app.js.
const appJs = `export const nodes = [];
export const dictionary = {
		"/(app)": [4,[2]],
		"/(app)/files": [9,[2]],
		"/(app)/admin": [5,[2,3]],
		"/login": [14],
		"/setup": [15]
	};

export const hooks = {};`;

const N = '.svelte-kit/generated/build/client-optimized';

// A manifest shaped like the real one: three client entries, the root layout
// (node 0), the (app) layout (node 2), the home page (node 4), a page that
// does not open at "/" (node 9), and a lazy chunk only a dynamicImport reaches.
const manifest: Record<
	string,
	{ file: string; isEntry?: boolean; imports?: string[]; dynamicImports?: string[] }
> = {
	[`${N}/app.js`]: {
		file: '_app/immutable/entry/app.js',
		isEntry: true,
		imports: ['_shared.js'],
		dynamicImports: [`${N}/nodes/0.js`, `${N}/nodes/2.js`, `${N}/nodes/4.js`, `${N}/nodes/9.js`]
	},
	'node_modules/@sveltejs/kit/src/runtime/client/entry.js': {
		file: '_app/immutable/entry/start.js',
		isEntry: true,
		imports: ['_shared.js']
	},
	'node_modules/@sveltejs/kit/src/runtime/client/payload.js': {
		file: '_app/immutable/entry/payload.js',
		isEntry: true
	},
	[`${N}/nodes/0.js`]: {
		file: '_app/immutable/nodes/0.js',
		isEntry: true,
		imports: ['_shared.js']
	},
	[`${N}/nodes/2.js`]: {
		file: '_app/immutable/nodes/2.js',
		isEntry: true,
		imports: ['_shell.js'],
		dynamicImports: ['_lazy.js', 'src/lib/upload/tus-engine.ts']
	},
	[`${N}/nodes/4.js`]: {
		file: '_app/immutable/nodes/4.js',
		isEntry: true,
		imports: ['_shell.js']
	},
	[`${N}/nodes/9.js`]: {
		file: '_app/immutable/nodes/9.js',
		isEntry: true,
		imports: ['_explorer.js']
	},
	'_shared.js': { file: '_app/immutable/chunks/shared.js' },
	'_shell.js': { file: '_app/immutable/chunks/shell.js', imports: ['_shared.js'] },
	'_explorer.js': { file: '_app/immutable/chunks/explorer.js' },
	'_lazy.js': { file: '_app/immutable/chunks/lazy.js' },
	// Fetched when idle at every opening (IDLE_IMPORTS): counted, with its imports.
	'src/lib/upload/tus-engine.ts': {
		file: '_app/immutable/chunks/tus-engine.js',
		imports: ['_shared.js', '_tus-dep.js']
	},
	'_tus-dep.js': { file: '_app/immutable/chunks/tus-dep.js' }
};

// Hard to compress, so every file weighs about as much as its content.
function noise(seed: number, length: number): string {
	let x = seed;
	let out = '';
	for (let i = 0; i < length; i++) {
		x = (x * 1103515245 + 12345) & 0x7fffffff;
		out += String.fromCharCode(33 + (x % 90));
	}
	return out;
}

const contents: Record<string, string> = Object.fromEntries(
	Object.values(manifest).map((e, i) => [e.file, noise(i + 1, 1000 + i * 100)])
);
const read = (file: string) => contents[file];
const routes = parseRoutes(appJs);

// The files loaded at "/": every one but node 9, its chunk and the lazy one
// (the idle-preloaded tus engine and its own import are loaded).
const counted = [
	'_app/immutable/entry/app.js',
	'_app/immutable/entry/start.js',
	'_app/immutable/entry/payload.js',
	'_app/immutable/nodes/0.js',
	'_app/immutable/nodes/2.js',
	'_app/immutable/nodes/4.js',
	'_app/immutable/chunks/shared.js',
	'_app/immutable/chunks/shell.js',
	'_app/immutable/chunks/tus-engine.js',
	'_app/immutable/chunks/tus-dep.js'
];

describe('parseRoutes', () => {
	it('lists the layouts, then the page, of each route', () => {
		expect(routes.get('/(app)')).toEqual([2, 4]);
		expect(routes.get('/(app)/admin')).toEqual([2, 3, 5]);
		expect(routes.get('/login')).toEqual([14]);
		expect(routes.size).toBe(5);
	});

	it('refuses a file without a route table', () => {
		expect(() => parseRoutes('export const nodes = [];')).toThrow(/dictionary/);
		expect(() => parseRoutes('export const dictionary = {\n};')).toThrow(/no route/);
	});
});

describe('startKeys', () => {
	it('takes the client entries, the root layout, the (app) layout and the home page', () => {
		const files = startKeys(manifest, routes).map((k: string) => manifest[k].file);
		expect(files.sort()).toEqual(
			[
				'_app/immutable/entry/app.js',
				'_app/immutable/entry/start.js',
				'_app/immutable/entry/payload.js',
				'_app/immutable/nodes/0.js',
				'_app/immutable/nodes/2.js',
				'_app/immutable/nodes/4.js',
				'src/lib/upload/tus-engine.ts'
			]
				.map((f) => (f.startsWith('src/') ? manifest[f].file : f))
				.sort()
		);
	});

	it('fails when the route or a node is missing, instead of measuring less', () => {
		expect(() => startKeys(manifest, routes, '/nowhere')).toThrow(/not found/);
		expect(() => startKeys(manifest, new Map([['/(app)', [2, 7]]]), '/(app)')).toThrow(
			/node 7/
		);
		const { [`${N}/nodes/0.js`]: _root, ...withoutRoot } = manifest;
		expect(_root).toBeDefined();
		expect(() => startKeys(withoutRoot, routes)).toThrow(/node 0/);
	});

	it('fails when a declared idle import is not in the manifest', () => {
		const { 'src/lib/upload/tus-engine.ts': _tus, ...withoutTus } = manifest;
		expect(_tus).toBeDefined();
		expect(() => startKeys(withoutTus, routes)).toThrow(/idle import .*tus-engine/);
		expect(() => measure(withoutTus, routes, read)).toThrow(/idle import/);
	});
});

describe('closure and measure', () => {
	it('follows static imports and leaves dynamic imports and other pages out', () => {
		const files = closure(manifest, startKeys(manifest, routes)).map(
			(k: string) => manifest[k].file
		);
		expect(files.sort()).toEqual([...counted].sort());
		expect(files).not.toContain('_app/immutable/chunks/lazy.js');
		expect(files).not.toContain('_app/immutable/nodes/9.js');
		expect(files).not.toContain('_app/immutable/chunks/explorer.js');
	});

	it('counts a shared chunk once and sums the gzip size of each counted file', () => {
		const result = measure(manifest, routes, read);
		expect(result.files.map((f: { file: string }) => f.file).sort()).toEqual(
			[...counted].sort()
		);
		const expected = counted.reduce((sum, f) => sum + gzipSize(contents[f]), 0);
		expect(result.total).toBe(expected);
		// Largest first.
		const sizes = result.files.map((f: { bytes: number }) => f.bytes);
		expect(sizes).toEqual([...sizes].sort((a: number, b: number) => b - a));
	});

	it('fails on a manifest that points at a missing chunk', () => {
		const broken = { ...manifest, '_shell.js': { file: 'x.js', imports: ['_gone.js'] } };
		expect(() => measure(broken, routes, read)).toThrow(/_gone\.js/);
	});

	it('ignores files that are not JavaScript', () => {
		const withCss = { ...manifest, '_shared.js': { file: 'chunks/shared.css' } };
		const result = measure(withCss, routes, read);
		expect(result.files.map((f: { file: string }) => f.file)).not.toContain(
			'chunks/shared.css'
		);
	});
});

describe('the two budgets', () => {
	it('budgets 32 KiB for what is fetched when idle', () => {
		expect(IDLE_BUDGET_BYTES).toBe(32 * 1024);
	});

	it('splits the opening from the idle chunks, and the two add up to the whole', () => {
		const { opening, idle } = measureSplit(manifest, routes, read);
		const openingFiles = opening.files.map((f: { file: string }) => f.file);
		expect(openingFiles).not.toContain('_app/immutable/chunks/tus-engine.js');
		expect(idle.files.map((f: { file: string }) => f.file).sort()).toEqual([
			'_app/immutable/chunks/tus-dep.js',
			'_app/immutable/chunks/tus-engine.js'
		]);
		expect(opening.total + idle.total).toBe(measure(manifest, routes, read).total);
	});

	it('counts a chunk shared with the opening once, at opening', () => {
		const { opening, idle } = measureSplit(manifest, routes, read);
		expect(opening.files.map((f: { file: string }) => f.file)).toContain(
			'_app/immutable/chunks/shared.js'
		);
		expect(idle.files.map((f: { file: string }) => f.file)).not.toContain(
			'_app/immutable/chunks/shared.js'
		);
	});
});

describe('idle imports', () => {
	it('counts a chunk imported when idle with its static imports, but not a plain lazy one', () => {
		const files = measure(manifest, routes, read).files.map((f: { file: string }) => f.file);
		expect(files).toContain('_app/immutable/chunks/tus-engine.js');
		expect(files).toContain('_app/immutable/chunks/tus-dep.js');
		expect(files).not.toContain('_app/immutable/chunks/lazy.js');
	});

	it('costs exactly the idle chunk and its own imports', () => {
		const withIdle = measure(manifest, routes, read).total;
		const without = measure(manifest, routes, read, '/(app)', []).total;
		expect(withIdle - without).toBe(
			gzipSize(contents['_app/immutable/chunks/tus-engine.js']) +
				gzipSize(contents['_app/immutable/chunks/tus-dep.js'])
		);
	});

	// Reads the real sources: an idle preload added without declaring it would
	// load at every opening and stay out of the measure.
	it('declares every chunk the sources preload when idle', () => {
		const src = fileURLToPath(new URL('../src', import.meta.url));
		const web = dirname(src);
		const sources: string[] = [];
		const walk = (dir: string) => {
			for (const entry of readdirSync(dir, { withFileTypes: true })) {
				const path = join(dir, entry.name);
				if (entry.isDirectory()) walk(path);
				else if (/\.(ts|svelte)$/.test(entry.name) && !/\.(test|spec)\./.test(entry.name))
					sources.push(path);
			}
		};
		walk(src);
		const idle = new Set<string>();
		for (const path of sources) {
			const text = readFileSync(path, 'utf8');
			if (!/requestIdleCallback|\.preload\(\)/.test(text)) continue;
			for (const m of text.matchAll(/import\(\s*['"](\.[^'"]+)['"]\s*\)/g)) {
				idle.add(relative(web, resolve(dirname(path), m[1])).replaceAll('\\', '/'));
			}
		}
		// The loader exists: the scan is not passing because it found nothing.
		expect([...idle]).toContain('src/lib/upload/tus-engine.ts');
		for (const chunk of idle) expect(IDLE_IMPORTS).toContain(chunk);
	});
});

// Against the real build (`npm run build` first; skipped without one, the
// frontend CI job runs it after the build): the fixtures above cannot catch a
// change in the shape of the real manifest or of app.js.
const realClient = fileURLToPath(new URL('../.svelte-kit/output/client', import.meta.url));
const realApp = fileURLToPath(
	new URL('../.svelte-kit/generated/build/client-optimized/app.js', import.meta.url)
);
describe.skipIf(!existsSync(join(realClient, '.vite/manifest.json')) || !existsSync(realApp))(
	'the real build',
	() => {
		const realManifest = () =>
			JSON.parse(readFileSync(join(realClient, '.vite/manifest.json'), 'utf8'));
		const realRoutes = () => parseRoutes(readFileSync(realApp, 'utf8'));
		const realRead = (file: string) => readFileSync(join(realClient, file));

		it('has the home route and every declared idle import', () => {
			expect(realRoutes().has('/(app)')).toBe(true);
			for (const key of IDLE_IMPORTS) expect(realManifest()[key]?.file).toMatch(/\.js$/);
		});

		it('counts the idle chunks the browser fetches at opening', () => {
			const m = realManifest();
			const withIdle = measure(m, realRoutes(), realRead);
			const without = measure(m, realRoutes(), realRead, '/(app)', []);
			for (const key of IDLE_IMPORTS) {
				expect(withIdle.files.map((f: { file: string }) => f.file)).toContain(m[key].file);
				expect(without.files.map((f: { file: string }) => f.file)).not.toContain(
					m[key].file
				);
			}
			expect(withIdle.total).toBeGreaterThan(without.total);
		});

		it('keeps the 3D viewer out of the opening, worker included, under its budget', () => {
			const m = realManifest();
			const key = 'src/lib/preview/model3d/engine.ts';
			expect(LAZY_BUDGETS[key]).toBe(256_000);
			const lazy = measureLazy(m, realRoutes(), realRead, key);
			expect(lazy.atOpening).toBe(false);
			expect(
				lazy.files.some((f: { file: string }) => /\/workers\/mesh\.worker/.test(f.file))
			).toBe(true);
			// three.js alone is over 100 KiB: a measure below it missed the chunk.
			expect(lazy.total).toBeGreaterThan(100_000);
			expect(lazy.total).toBeLessThanOrEqual(LAZY_BUDGETS[key]);
			const opening = measure(m, realRoutes(), realRead).files.map(
				(f: { file: string }) => f.file
			);
			expect(opening).not.toContain(m[key].file);
		});

		it('stays 5 KiB under the budget (195 KiB, written out here, not read from the constant)', () => {
			const { opening } = measureSplit(realManifest(), realRoutes(), realRead);
			expect(opening.total).toBeLessThanOrEqual(199_680);
		});

		it('keeps the parts the first screen does not draw out of the opening', () => {
			const m = realManifest();
			const { opening } = measureSplit(m, realRoutes(), realRead);
			const atOpening = new Set(opening.files.map((f: { file: string }) => f.file));
			// Each one is a chunk of its own (a dynamic entry): imported statically it would
			// merge into the layout's chunk and lose its key.
			for (const key of [
				'src/lib/components/upload/UploadWatch.svelte',
				'src/lib/components/upload/UploadPanel.svelte',
				'src/lib/components/app/SidebarDrawer.svelte',
				'src/lib/components/storage/move/MoveBanner.svelte'
			]) {
				expect(m[key]?.file, `${key} is not a chunk of its own`).toMatch(/\.js$/);
				expect(atOpening.has(m[key].file), `${key} is loaded at opening`).toBe(false);
			}
		});

		// The file pages (#166): the rows, menus and bars call the quick gestures
		// (quick-actions.ts) while they are drawn; the rest of `actions.ts` (upload
		// queue, conflict questions, move, zip) comes with the gate, at the first gesture.
		it.each([
			'/(app)/files',
			'/(app)/files/[id]',
			'/(app)/recent',
			'/(app)/favorites',
			'/(app)/spaces/[id]'
		])('keeps the upload queue and the file actions out of the opening of %s', (route) => {
			const m = realManifest();
			expect(realRoutes().has(route), `${route} is not a route any more`).toBe(true);
			const { opening } = measureSplit(m, realRoutes(), realRead, route);
			const atOpening = new Set(opening.files.map((f: { file: string }) => f.file));
			const built = Object.values(m as Record<string, { file: string }>)
				.map((entry) => entry.file)
				.filter((file) => file.endsWith('.js'));
			// The queue's task ids only. The texts of the other forms and questions sit in
			// message chunks that a file page's own components share, so they prove nothing here.
			for (const marker of ['upload-${']) {
				const holders = built.filter((file) => realRead(file).toString().includes(marker));
				expect(holders.length, `${marker} is not in the build any more`).toBeGreaterThan(0);
				expect(
					holders.filter((file) => atOpening.has(file)),
					`${marker} is loaded at opening of ${route}`
				).toEqual([]);
			}
			// The two dialogs bring `actions.ts` with them: each is a chunk of its own, fetched
			// when it opens, so neither is at opening.
			for (const key of [
				'src/lib/components/app/NameDialog.svelte',
				'src/lib/components/app/MoveDialog.svelte',
				'src/lib/files/actions.ts'
			]) {
				expect(m[key]?.file, `${key} is not a chunk of its own`).toMatch(/\.js$/);
				expect(atOpening.has(m[key].file), `${key} is loaded at opening of ${route}`).toBe(
					false
				);
			}
		});

		it('keeps the upload queue and the file actions out of the opening', () => {
			const m = realManifest();
			const { opening } = measureSplit(m, realRoutes(), realRead);
			const atOpening = new Set(opening.files.map((f: { file: string }) => f.file));
			const built = Object.values(m as Record<string, { file: string }>)
				.map((entry) => entry.file)
				.filter((file) => file.endsWith('.js'));
			// A text only that code writes: the queue's task ids, and a message that only the
			// file picker of `actions.ts` uses; then the same for the three split modules. The build must hold each one (a renamed text would
			// pass for nothing), and not in a file loaded at opening.
			for (const marker of [
				'upload-${',
				'nothing to upload',
				// The texts of the mount forms and of the quota forms.
				'Give this space a name.',
				'no limit'
			]) {
				const holders = built.filter((file) => realRead(file).toString().includes(marker));
				expect(holders.length, `${marker} is not in the build any more`).toBeGreaterThan(0);
				expect(
					holders.filter((file) => atOpening.has(file)),
					`${marker} is loaded at opening`
				).toEqual([]);
			}
		});
	}
);

describe('measureLazy', () => {
	const lazyManifest = {
		...manifest,
		'src/viewer.ts': {
			file: '_app/immutable/chunks/viewer.js',
			imports: ['_shared.js', '_three.js']
		},
		'_three.js': { file: '_app/immutable/chunks/three.js' },
		_worker_w: { file: '_app/immutable/workers/mesh.worker-X.js' }
	};
	const files: Record<string, string> = {
		'_app/immutable/chunks/viewer.js': 'new Worker(new URL("../workers/mesh.worker-X.js"))',
		'_app/immutable/chunks/three.js': 'x'.repeat(500),
		'_app/immutable/workers/mesh.worker-X.js': 'worker'
	};
	const lazyRead = (file: string) => files[file] ?? read(file);

	it('counts the chunk, its imports not loaded at opening, and the worker it starts', () => {
		const lazy = measureLazy(lazyManifest, routes, lazyRead, 'src/viewer.ts');
		expect(lazy.files.map((f: { file: string }) => f.file).sort()).toEqual([
			'_app/immutable/chunks/three.js',
			'_app/immutable/chunks/viewer.js',
			'_app/immutable/workers/mesh.worker-X.js'
		]);
		expect(lazy.atOpening).toBe(false);
	});

	it('says when the opening reaches the chunk, and fails on a missing one', () => {
		const reached = structuredClone(lazyManifest);
		reached[`${N}/nodes/4.js`].imports = ['src/viewer.ts'];
		expect(measureLazy(reached, routes, lazyRead, 'src/viewer.ts').atOpening).toBe(true);
		expect(() => measureLazy(lazyManifest, routes, lazyRead, 'src/gone.ts')).toThrow(/renamed/);
	});
});

describe('gzipSize', () => {
	it('compresses at level 9, the strongest', () => {
		const text = Array.from(
			{ length: 400 },
			(_, i) => `export const v${i} = "${noise(i, 12)}";`
		)
			.join('\n')
			.repeat(3);
		const level9 = gzipSync(text, { level: 9 }).length;
		// The content must tell the levels apart for this test to mean anything.
		expect(gzipSync(text, { level: 1 }).length).toBeGreaterThan(level9);
		expect(gzipSize(text)).toBe(level9);
	});
});

describe('report', () => {
	const result = { files: [{ file: 'a.js', bytes: 2048 }], total: 2048 };
	it('says what is left under the budget and how far over it', () => {
		expect(report(result, 4096)).toMatch(
			/2048 bytes gzip \(2\.0 KiB\)[\s\S]*2048 bytes \(2\.0 KiB\) left/
		);
		expect(report(result, 1024)).toMatch(/OVER by 1024 bytes/);
	});
	it('budgets 200 KiB', () => {
		expect(BUDGET_BYTES).toBe(200 * 1024);
	});
});

describe('the command', () => {
	const dir = mkdtempSync(join(tmpdir(), 'js-budget-test-'));
	afterAll(() => rmSync(dir, { recursive: true, force: true }));

	mkdirSync(join(dir, '.vite'), { recursive: true });
	writeFileSync(join(dir, '.vite/manifest.json'), JSON.stringify(manifest));
	writeFileSync(join(dir, 'app.js'), appJs);
	for (const [file, content] of Object.entries(contents)) {
		mkdirSync(join(dir, file, '..'), { recursive: true });
		writeFileSync(join(dir, file), content);
	}
	// The opening is measured without the idle chunks; those have their own budget.
	const { opening, idle } = measureSplit(manifest, routes, read);
	const total = opening.total;

	const run = (limit: number, idleLimit = IDLE_BUDGET_BYTES) =>
		spawnSync(
			process.execPath,
			[
				script,
				...['--client', dir, '--app', join(dir, 'app.js')],
				...['--limit', String(limit), '--idle-limit', String(idleLimit)]
			],
			{ encoding: 'utf8' }
		);

	it('passes at the limit and prints the files and the total', () => {
		const r = run(total);
		expect(r.status).toBe(0);
		expect(r.stdout).toContain(`${counted.length - 2} files, ${total} bytes gzip`);
		for (const f of counted) expect(r.stdout).toContain(f);
		expect(r.stdout).not.toContain('lazy.js');
	});

	it('prints the idle chunks apart, with their own total', () => {
		const r = run(total);
		const [atOpening, whenIdle] = r.stdout.split('once the first screen is idle');
		expect(atOpening).not.toContain('tus-engine.js');
		expect(whenIdle).toContain('tus-engine.js');
		expect(whenIdle).toContain('tus-dep.js');
		expect(whenIdle).toContain(`2 files, ${idle.total} bytes gzip`);
	});

	it('fails one byte over the idle budget, not the opening one', () => {
		const r = run(total, idle.total - 1);
		expect(r.status).toBe(1);
		expect(r.stderr).toContain('fetched when idle is over its budget');
		expect(r.stderr).not.toContain('loaded at opening is over');
		expect(run(total, idle.total).status).toBe(0);
	});

	it('fails one byte over the limit', () => {
		const r = run(total - 1);
		expect(r.status).toBe(1);
		expect(r.stdout).toContain('OVER by 1 bytes');
		expect(r.stderr).toContain('over the budget');
	});

	it('fails on a manifest it cannot read', () => {
		const r = spawnSync(process.execPath, [script, '--client', join(dir, 'nowhere')], {
			encoding: 'utf8'
		});
		expect(r.status).toBe(1);
		expect(r.stderr).toContain('js-budget:');
	});
});
