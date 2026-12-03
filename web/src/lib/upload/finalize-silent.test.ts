import { describe, expect, it } from 'vitest';
import { waitForFinalize, type FinalizeDeps } from './finalize.ts';

describe('waitForFinalize, network errors', () => {
	it('gives up after exactly 5 answers lost in a row', async () => {
		let fetches = 0;
		const deps: FinalizeDeps = {
			now: () => 0,
			// A runaway loop is stopped after 100 sleeps instead of hanging the suite.
			sleep: () => Promise.resolve(fetches < 100),
			fetchFn: (() => {
				fetches++;
				return Promise.reject(new TypeError('network down'));
			}) as typeof fetch
		};
		const result = await waitForFinalize('/u/1', new AbortController().signal, deps);
		expect(result.kind).toBe('failed');
		expect(fetches).toBe(5);
	});
});
