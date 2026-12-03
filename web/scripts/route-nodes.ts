import type { Plugin } from 'vite';

/*
 * SvelteKit asks for the modules of a route's layouts and page on every
 * navigation, through the loaders of its generated `app.js`
 * (`() => import('./nodes/3')`). In the build, Vite wraps each of these
 * imports in its preload helper, which resolves the URL of every chunk the
 * node depends on (about 200 for an explorer route) before it looks whether
 * it was preloaded already, then waits for them all. Going back to a folder or
 * opening one again paid that each time: about 20 ms of script with the CPU
 * slowed 4 times, then a chain of tasks for the imports (#199).
 *
 * This plugin makes each loader keep its promise: the first call loads the
 * node (preload included, as before), the next ones get the module at once.
 * A failed load is forgotten, so the next navigation tries again.
 */

/** The generated `app.js` of the client: `dev/client` in dev, `build/client(-optimized)` in a build. */
const APP =
	/[\\/]\.svelte-kit[\\/]generated[\\/](?:dev|build)[\\/]client(?:-optimized)?[\\/]app\.js$/;

/** A node loader as SvelteKit writes it. */
const LOADER = /\(\) => import\((['"])\.\/nodes\/(\d+)\1\)/g;

/** Any dynamic import of a node, however SvelteKit spells it: each one must be a loader matched above. */
const ANY_NODE_IMPORT = /\bimport\(\s*[^)]*\/nodes\/[^)]*\)/g;

const ONCE = 'once_route_node';

const HELPER = `const ${ONCE} = (load) => {
	let promise;
	return () =>
		(promise ??= load().catch((error) => {
			promise = undefined;
			throw error;
		}));
};
`;

/**
 * Wraps every node loader of a generated `app.js` so that it loads once.
 * Throws when it finds none, or when some node imports are not written like
 * the others: SvelteKit changed how it writes them, and the plugin would
 * silently leave them loading on every navigation.
 */
export function onceRouteNodes(code: string): string {
	let count = 0;
	const out = code.replace(LOADER, (loader) => {
		count++;
		return `${ONCE}(${loader})`;
	});
	if (count === 0) {
		throw new Error('route-nodes: no node loader found in the generated app.js of SvelteKit');
	}
	const imports = code.match(ANY_NODE_IMPORT)?.length ?? 0;
	if (count !== imports) {
		throw new Error(
			`route-nodes: ${count} of ${imports} node imports match the loader SvelteKit used to write in its generated app.js`
		);
	}
	return HELPER + out;
}

export function routeNodesOnce(): Plugin {
	return {
		name: 'orrby-route-nodes-once',
		transform(code, id) {
			if (!APP.test(id.split('?')[0])) return null;
			return { code: onceRouteNodes(code), map: null };
		}
	};
}

export { APP as GENERATED_APP };
