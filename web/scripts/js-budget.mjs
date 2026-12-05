// Measures the JavaScript the app loads when it opens and fails above the
// budget (PLAN section 9.2: 200 KiB gzip), so every web change is measured.
//
// What opens at "/": the three client entries that 200.html loads (start,
// payload, app), the root layout, the (app) layout and the (app) home page,
// each with every static import, transitively. The layouts and the page are
// not in the modulepreload list: the router loads them with import(), so
// counting the preloads alone undercounts. Dynamic imports (a viewer, a
// language pack, another screen) are lazy and not counted. The chunks in
// IDLE_IMPORTS are fetched by the app itself at every opening, but only once
// the first screen is drawn and the browser is idle (requestIdleCallback): they
// do not delay the opening, so they are measured apart, against their own
// smaller budget (owner's decision, 16/11/2026), with their static imports.
//
// Each file is compressed alone with gzip level 9 (the size on the wire is a
// little larger: the server sends the .gz written by precompress.mjs).
//
// Run after `npm run build` (see `npm run budget`):
//   node scripts/js-budget.mjs [--limit <bytes>] [--route <route>] [--client <dir>] [--app <app.js>]
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { constants, gzipSync } from 'node:zlib';

/** 200 KiB: what runs before the first screen. */
export const BUDGET_BYTES = 204_800;

/** 32 KiB: what the app fetches by itself once the first screen is idle. */
export const IDLE_BUDGET_BYTES = 32_768;

/**
 * Lazy chunks with a budget of their own (manifest key: the source file the
 * app loads with import()), counted with their static imports that the
 * opening does not already load, and the workers they start (gzip -9 each).
 * The script also fails when one of them is reached at opening. The 3D
 * viewer: load.ts imports engine.ts (three.js, its controls and glTF loader,
 * the worker of the STL, OBJ and 3MF readers).
 */
export const LAZY_BUDGETS = { 'src/lib/preview/model3d/engine.ts': 256_000 };

/** The route whose page is the first screen of a signed-in user. */
export const HOME_ROUTE = '/(app)';

/**
 * Chunks loaded with import() at every opening, when the browser is idle
 * (manifest keys: the source file). They count against IDLE_BUDGET_BYTES,
 * not the opening budget. A test reads the source and fails when an idle
 * preload is not declared here, and the script fails when one is not in the
 * manifest (renamed or removed: fix the list, do not drop the measure).
 */
export const IDLE_IMPORTS = ['src/lib/upload/tus-engine.ts'];

/**
 * Reads the route table of SvelteKit's generated client app.js:
 * `"/(app)": [4,[2]]` is a page in node 4 under the layout in node 2. The
 * root layout is always node 0 and is not listed.
 * @param {string} source
 * @returns {Map<string, number[]>} route -> node numbers (layouts, then page)
 */
export function parseRoutes(source) {
	const start = source.indexOf('export const dictionary');
	if (start < 0) throw new Error('app.js has no route dictionary: has SvelteKit changed it?');
	const end = source.indexOf('};', start);
	const block = source.slice(start, end < 0 ? undefined : end);
	const routes = new Map();
	for (const m of block.matchAll(/"([^"]+)":\s*\[\s*(\d+)\s*(?:,\s*\[([\d,\s]*)\])?\s*\]/g)) {
		const layouts = (m[3] ?? '')
			.split(',')
			.map((s) => s.trim())
			.filter(Boolean)
			.map(Number);
		routes.set(m[1], [...layouts, Number(m[2])]);
	}
	if (routes.size === 0) throw new Error('no route found in the app.js dictionary');
	return routes;
}

/**
 * The manifest keys to start from: the client entries (not the route nodes)
 * and the nodes the home route opens, the root layout (node 0) included.
 * @param {Record<string, { isEntry?: boolean }>} manifest
 * @param {Map<string, number[]>} routes
 * @param {string} [route]
 * @param {string[]} [idle] manifest keys of the chunks fetched when idle at opening
 * @returns {string[]}
 */
export function startKeys(manifest, routes, route = HOME_ROUTE, idle = IDLE_IMPORTS) {
	const nodes = routes.get(route);
	if (!nodes) throw new Error(`route ${route} not found in app.js: was it renamed?`);
	const keys = Object.keys(manifest);
	const starts = keys.filter((k) => manifest[k].isEntry && !/\/nodes\/\d+\.js$/.test(k));
	if (starts.length === 0) throw new Error('the manifest has no client entry');
	for (const n of [0, ...nodes]) {
		const key = keys.find((k) => k.endsWith(`/nodes/${n}.js`));
		if (!key) throw new Error(`node ${n} is not in the manifest`);
		starts.push(key);
	}
	for (const key of idle) {
		if (!manifest[key])
			throw new Error(`idle import ${key} is not in the manifest: was it renamed?`);
		starts.push(key);
	}
	return [...new Set(starts)];
}

/**
 * Follows the static imports (not dynamicImports) of every start.
 * @param {Record<string, { file: string, imports?: string[] }>} manifest
 * @param {string[]} starts
 * @returns {string[]} the manifest keys reached, starts included
 */
export function closure(manifest, starts) {
	const seen = new Set();
	const visit = (key) => {
		if (seen.has(key)) return;
		if (!manifest[key]) throw new Error(`manifest key ${key} is missing`);
		seen.add(key);
		for (const dep of manifest[key].imports ?? []) visit(dep);
	};
	starts.forEach(visit);
	return [...seen];
}

/**
 * Size of the content once gzipped at level 9.
 * @param {Buffer | string} content
 */
export function gzipSize(content) {
	return gzipSync(content, { level: constants.Z_BEST_COMPRESSION }).length;
}

/**
 * @param {Record<string, { file: string, imports?: string[], isEntry?: boolean }>} manifest
 * @param {Map<string, number[]>} routes
 * @param {(file: string) => Buffer | string} read reads a built file by its manifest path
 * @param {string} [route]
 * @param {string[]} [idle]
 * @returns {{ files: { file: string, bytes: number }[], total: number }}
 */
export function measure(manifest, routes, read, route = HOME_ROUTE, idle = IDLE_IMPORTS) {
	const keys = closure(manifest, startKeys(manifest, routes, route, idle));
	const files = keys
		.map((k) => manifest[k].file)
		.filter((f) => f.endsWith('.js'))
		.map((file) => ({ file, bytes: gzipSize(read(file)) }))
		.sort((a, b) => b.bytes - a.bytes || a.file.localeCompare(b.file));
	return { files, total: files.reduce((sum, f) => sum + f.bytes, 0) };
}

/**
 * The opening without the idle chunks, and the idle chunks alone (the files
 * they add to the opening).
 * @param {Record<string, { file: string, imports?: string[], isEntry?: boolean }>} manifest
 * @param {Map<string, number[]>} routes
 * @param {(file: string) => Buffer | string} read
 * @param {string} [route]
 * @param {string[]} [idle]
 */
export function measureSplit(manifest, routes, read, route = HOME_ROUTE, idle = IDLE_IMPORTS) {
	const opening = measure(manifest, routes, read, route, []);
	const both = measure(manifest, routes, read, route, idle);
	const atOpening = new Set(opening.files.map((f) => f.file));
	const files = both.files.filter((f) => !atOpening.has(f.file));
	return { opening, idle: { files, total: files.reduce((sum, f) => sum + f.bytes, 0) } };
}

/**
 * A lazy chunk: what it adds to the opening (its static imports not loaded
 * at opening, and the workers whose file its chunks name), and whether the
 * opening reaches it.
 * @param {Record<string, { file: string, imports?: string[], isEntry?: boolean }>} manifest
 * @param {Map<string, number[]>} routes
 * @param {(file: string) => Buffer | string} read
 * @param {string} key
 * @param {string} [route]
 */
export function measureLazy(manifest, routes, read, key, route = HOME_ROUTE) {
	if (!manifest[key])
		throw new Error(`lazy chunk ${key} is not in the manifest: was it renamed?`);
	const opening = new Set(closure(manifest, startKeys(manifest, routes, route, IDLE_IMPORTS)));
	const chunks = closure(manifest, [key])
		.filter((k) => !opening.has(k))
		.map((k) => manifest[k].file)
		.filter((f) => f.endsWith('.js'));
	const text = chunks.map((f) => read(f).toString()).join('\n');
	const workers = Object.values(manifest)
		.map((entry) => entry.file)
		.filter((f) => f.includes('/workers/') && text.includes(f.slice(f.lastIndexOf('/') + 1)));
	const files = [...new Set([...chunks, ...workers])]
		.map((file) => ({ file, bytes: gzipSize(read(file)) }))
		.sort((a, b) => b.bytes - a.bytes || a.file.localeCompare(b.file));
	return {
		files,
		total: files.reduce((sum, f) => sum + f.bytes, 0),
		atOpening: opening.has(key)
	};
}

/** @param {number} n */
const kib = (n) => (n / 1024).toFixed(1);

/**
 * The report the CI prints.
 * @param {{ files: { file: string, bytes: number }[], total: number }} result
 * @param {number} limit
 */
export function report({ files, total }, limit, when = 'at opening', what = 'budget') {
	const lines = files.map((f) => `${String(f.bytes).padStart(8)}  ${f.file}`);
	lines.push(
		'',
		`${files.length} files, ${total} bytes gzip (${kib(total)} KiB) ${when}`,
		`${what} ${limit} bytes (${kib(limit)} KiB), ` +
			(total > limit
				? `OVER by ${total - limit} bytes (${kib(total - limit)} KiB)`
				: `${limit - total} bytes (${kib(limit - total)} KiB) left`)
	);
	return lines.join('\n');
}

/** @param {string[]} argv */
function main(argv) {
	/** @param {string} name @param {string | number} fallback */
	const opt = (name, fallback) => {
		const i = argv.indexOf(name);
		return i >= 0 ? argv[i + 1] : fallback;
	};
	const limit = Number(opt('--limit', BUDGET_BYTES));
	if (!Number.isInteger(limit) || limit <= 0) throw new Error('--limit takes a number of bytes');
	const idleLimit = Number(opt('--idle-limit', IDLE_BUDGET_BYTES));
	if (!Number.isInteger(idleLimit) || idleLimit <= 0)
		throw new Error('--idle-limit takes a number of bytes');
	const client = String(opt('--client', '.svelte-kit/output/client'));
	const appJs = String(opt('--app', '.svelte-kit/generated/build/client-optimized/app.js'));
	const manifest = JSON.parse(readFileSync(join(client, '.vite/manifest.json'), 'utf8'));
	const routes = parseRoutes(readFileSync(appJs, 'utf8'));
	const { opening, idle } = measureSplit(
		manifest,
		routes,
		(file) => readFileSync(join(client, file)),
		String(opt('--route', HOME_ROUTE))
	);
	console.log(report(opening, limit));
	console.log('\nFetched by the app once the first screen is idle (IDLE_IMPORTS):');
	console.log(report(idle, idleLimit, 'when idle', 'idle budget'));
	for (const [key, budget] of Object.entries(LAZY_BUDGETS)) {
		// A build without the chunk (the command's own tests) is told, not failed: the
		// test "the real build" fails when the real manifest loses it.
		if (!manifest[key]) {
			console.warn(`\nLazy chunk ${key} is not in this build: not measured.`);
			continue;
		}
		const lazy = measureLazy(manifest, routes, (file) => readFileSync(join(client, file)), key);
		console.log(`\nLoaded lazily by ${key}:`);
		console.log(report(lazy, budget, 'when opened', 'lazy budget'));
		if (lazy.total > budget) {
			console.error(
				`\n${key} is over its budget: load a part of it apart, when it is needed.`
			);
			process.exitCode = 1;
		}
		if (lazy.atOpening) {
			console.error(`\n${key} is loaded at opening: import it with import() only.`);
			process.exitCode = 1;
		}
	}
	if (opening.total > limit) {
		console.error(
			'\nThe JS loaded at opening is over the budget. Load new screens and heavy ' +
				'libraries with import() so they stay out of this list (see CONTRIBUTING.md).'
		);
		process.exitCode = 1;
	}
	if (idle.total > idleLimit) {
		console.error(
			'\nThe JS fetched when idle is over its budget: load it when it is needed instead ' +
				'of preloading it (see CONTRIBUTING.md).'
		);
		process.exitCode = 1;
	}
}

if (process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1]) {
	try {
		main(process.argv.slice(2));
	} catch (error) {
		console.error(`js-budget: ${error instanceof Error ? error.message : error}`);
		process.exitCode = 1;
	}
}
