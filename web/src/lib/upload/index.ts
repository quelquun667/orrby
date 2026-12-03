import { MOCK_API, api } from '#lib/api/index.ts';
import type { UploadQueue } from './contract.ts';
import { createMockEngine } from './mock-engine.ts';
import { staleVersion } from '#lib/shell/stale.svelte.ts';
import { lazyEngine } from './lazy-engine.ts';
import { UploadQueueState } from './queue.svelte.ts';

export type * from './contract.ts';
export type { UploadTask } from './summary.ts';

/**
 * The queue with its state, for the panel: the rows, the summary, and pause,
 * resume, cancel, retry and clear. Under `npm run dev:mock` the bytes are
 * simulated; otherwise they go to the tus endpoint.
 */
/** The tus client is fetched once the first screen is drawn (idle), not with it. */
const tusEngine = lazyEngine(
	() => import('./tus-engine.ts').then((module) => module.createTusEngine()),
	{
		// A code that cannot be fetched twice in a row: the page is out of date.
		onLoadFailed: () => staleVersion.report(),
		onLoaded: () => staleVersion.recovered()
	}
);
if (!MOCK_API && typeof window !== 'undefined') {
	if (typeof window.requestIdleCallback === 'function') {
		window.requestIdleCallback(() => tusEngine.preload(), { timeout: 3000 });
	} else {
		setTimeout(() => tusEngine.preload(), 1000);
	}
}

export const uploads = new UploadQueueState({
	// The same test as MOCK_API, written here: the build folds it only inside
	// one module, and through MOCK_API the mock engine stayed in the opening JS.
	engine: import.meta.env.VITE_ORRBY_MOCK_API === '1' ? createMockEngine() : tusEngine,
	createFolder: async (request) => (await api.createFolder(request)).node,
	readName: async (nodeId) => (await api.getNode(nodeId)).node.name
});

/** The upload queue the explorer uses: it hands files over and learns what arrived. */
export const uploadQueue: UploadQueue = uploads;
