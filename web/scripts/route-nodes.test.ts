import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { GENERATED_APP, onceRouteNodes, routeNodesOnce } from './route-nodes.ts';

/** Runs a transformed `app.js` where `import()` is replaced by `load()`, and returns its nodes. */
function run(code: string, load: (path: string) => Promise<unknown>) {
	const body = onceRouteNodes(code)
		.replaceAll('import(', 'load(')
		.replace('export const', 'const');
	return new Function('load', `${body}\nreturn nodes;`)(load) as Array<() => Promise<unknown>>;
}

describe('route nodes loaded once (#199)', () => {
	it('wraps every node loader and keeps the rest', () => {
		const code = `export const nodes = [\n\t() => import('./nodes/0'),\n\t() => import("./nodes/12")\n];\nexport const hash = false;`;
		const out = onceRouteNodes(code);
		expect(out).toContain(`once_route_node(() => import('./nodes/0'))`);
		expect(out).toContain(`once_route_node(() => import("./nodes/12"))`);
		expect(out).toContain('export const hash = false;');
	});

	it('loads a node once and hands the same module after', async () => {
		const calls: string[] = [];
		const nodes = run(
			`export const nodes = [() => import('./nodes/0'), () => import('./nodes/1')];`,
			(path) => {
				calls.push(path);
				return Promise.resolve({ path });
			}
		);
		const first = await nodes[0]();
		expect(await nodes[0]()).toBe(first);
		await nodes[1]();
		expect(calls).toEqual(['./nodes/0', './nodes/1']);
	});

	it('forgets a failed load, so the next navigation tries again', async () => {
		let fail = true;
		let calls = 0;
		const nodes = run(`export const nodes = [() => import('./nodes/0')];`, () => {
			calls++;
			return fail ? Promise.reject(new Error('offline')) : Promise.resolve({ ok: true });
		});
		await expect(nodes[0]()).rejects.toThrow('offline');
		fail = false;
		expect(await nodes[0]()).toEqual({ ok: true });
		expect(calls).toBe(2);
	});

	it('refuses an app.js without a loader: SvelteKit changed its format', () => {
		expect(() => onceRouteNodes('export const nodes = [];')).toThrow(/no node loader/);
	});

	it('refuses an app.js where only some node imports match: SvelteKit changed one spelling', () => {
		const code = "export const nodes = [() => import('./nodes/0'), () => import(`./nodes/1`)];";
		expect(() => onceRouteNodes(code)).toThrow(/1 of 2 node imports/);
	});

	it('applies to the generated app.js of the dev server and of the build only', () => {
		const plugin = routeNodesOnce();
		const transform = plugin.transform as (code: string, id: string) => unknown;
		const code = `export const nodes = [() => import('./nodes/0')];`;
		expect(GENERATED_APP.test('/w/web/.svelte-kit/generated/dev/client/app.js')).toBe(true);
		expect(
			GENERATED_APP.test('/w/web/.svelte-kit/generated/build/client-optimized/app.js')
		).toBe(true);
		expect(
			transform(code, '/w/web/.svelte-kit/generated/dev/client/app.js?v=1')
		).not.toBeNull();
		expect(transform(code, '/w/web/src/app.js')).toBeNull();
		expect(transform(code, '/w/web/.svelte-kit/generated/build/server/app.js')).toBeNull();
	});

	it('matches the loaders SvelteKit writes', () => {
		// The template of SvelteKit's generated app.js: if it changes, the build stops (see above), and this says why.
		const writer = fileURLToPath(
			new URL(
				'../node_modules/@sveltejs/kit/src/core/sync/write_client_manifest.js',
				import.meta.url
			)
		);
		const template = readFileSync(writer, 'utf8').match(
			/return `(\(\) => import\([^`]*\))`/
		)?.[1];
		expect(template).toBe("() => import('./nodes/${i}')");
		const app = `export const nodes = [\n${[0, 1, 2].map((i) => template!.replace('${i}', String(i))).join(',\n')}\n];`;
		expect(onceRouteNodes(app).match(/once_route_node\(/g)).toHaveLength(3);
	});
});
