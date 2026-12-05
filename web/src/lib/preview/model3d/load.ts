/**
 * The 3D viewer's code (three.js, its orbit controls, its glTF loader, and
 * the worker that reads STL, OBJ and 3MF), loaded only when a 3D file is
 * opened. Every file is part of the build, so nothing is fetched from another
 * address. scripts/js-budget.mjs measures this lazy chunk (LAZY_BUDGETS).
 */
export type ModelModule = typeof import('./engine.ts');

let loaded: Promise<ModelModule> | null = null;

export function loadModelViewer(): Promise<ModelModule> {
	loaded ??= import('./engine.ts').catch((error: unknown) => {
		// A failed load (offline) can be tried again.
		loaded = null;
		throw error;
	});
	return loaded;
}
