import { describe, expect, it, vi } from 'vitest';
import { StaleVersion } from './stale.svelte.ts';
import { serverRunsThisVersion } from './version-check.ts';

/*
 * Two misses while the network looks present raise the banner, but Orrby
 * restarting or a Wi-Fi that drops for a moment look the same. The server is
 * then asked which build it serves: the tab's own build takes the banner
 * back, another build or silence leaves it.
 */

/** A watcher whose server answers what the test says, and whose pauses the test releases. */
function watcher(answers: Array<boolean | null>) {
	const clock = { now: 1_000_000 };
	const check = vi.fn(async () => (answers.length > 1 ? answers.shift()! : answers[0]!));
	const pauses: number[] = [];
	const stale = new StaleVersion(
		() => true,
		() => clock.now,
		check,
		async (ms) => {
			pauses.push(ms);
		}
	);
	const twoMisses = async () => {
		stale.report();
		clock.now += 10_000;
		stale.report();
		await vi.waitFor(() => expect(check).toHaveBeenCalled());
		await new Promise((done) => setTimeout(done, 0));
	};
	return { stale, check, pauses, clock, twoMisses };
}

describe('StaleVersion asks the server', () => {
	it('takes the banner back when the server serves the tab’s build', async () => {
		const { stale, twoMisses, clock } = watcher([true]);
		await twoMisses();
		expect(stale.stale).toBe(false);
		// The misses were forgotten: one more is only one.
		clock.now += 10_000;
		stale.report();
		expect(stale.stale).toBe(false);
	});

	it('leaves the banner when the server serves another build, and asks once', async () => {
		const { stale, check, twoMisses } = watcher([false]);
		await twoMisses();
		expect(stale.stale).toBe(true);
		expect(check).toHaveBeenCalledTimes(1);
	});

	it('asks again while the server does not answer, then takes it back on the same build', async () => {
		const { stale, check, pauses, twoMisses } = watcher([null, null, true]);
		await twoMisses();
		await vi.waitFor(() => expect(check).toHaveBeenCalledTimes(3));
		await new Promise((done) => setTimeout(done, 0));
		expect(stale.stale).toBe(false);
		expect(pauses).toEqual([10_000, 10_000]);
	});

	it('gives up after six silent asks and leaves the banner', async () => {
		const { stale, check, twoMisses } = watcher([null]);
		await twoMisses();
		await vi.waitFor(() => expect(check).toHaveBeenCalledTimes(6));
		await new Promise((done) => setTimeout(done, 0));
		expect(check).toHaveBeenCalledTimes(6);
		expect(stale.stale).toBe(true);
	});
});

/** A fetch that answers one body, or fails. */
function served(body: unknown, status = 200): typeof fetch {
	return vi.fn(async () =>
		body instanceof Error
			? Promise.reject(body)
			: new Response(typeof body === 'string' ? body : JSON.stringify(body), { status })
	) as unknown as typeof fetch;
}

describe('serverRunsThisVersion', () => {
	it('reads version.json without the cache', async () => {
		const fetcher = served({ version: '42' });
		expect(await serverRunsThisVersion(fetcher, '42')).toBe(true);
		expect(fetcher).toHaveBeenCalledWith('/_app/version.json', { cache: 'no-store' });
	});

	it('another build is false', async () => {
		expect(await serverRunsThisVersion(served({ version: '43' }), '42')).toBe(false);
	});

	it('no usable answer is null, never a verdict', async () => {
		expect(await serverRunsThisVersion(served(new TypeError('offline')), '42')).toBeNull();
		expect(await serverRunsThisVersion(served({ version: '42' }, 502), '42')).toBeNull();
		expect(await serverRunsThisVersion(served('<!doctype html>'), '42')).toBeNull();
		expect(await serverRunsThisVersion(served({ other: '42' }), '42')).toBeNull();
		expect(await serverRunsThisVersion(served({ version: 42 }), '42')).toBeNull();
		expect(await serverRunsThisVersion(served({ version: '' }), '42')).toBeNull();
		expect(await serverRunsThisVersion(served(null), '42')).toBeNull();
	});
});
