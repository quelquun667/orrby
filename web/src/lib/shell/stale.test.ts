import { describe, expect, it } from 'vitest';
import { StaleVersion } from './stale.svelte.ts';

/** A watcher with a clock and a network the test moves by hand. */
function watcher() {
	const clock = { now: 1_000_000, online: true };
	const stale = new StaleVersion(
		() => clock.online,
		() => clock.now
	);
	return { stale, clock };
}

describe('StaleVersion', () => {
	it('one failure is only a failure: no banner', () => {
		const { stale } = watcher();
		stale.report();
		expect(stale.stale).toBe(false);
	});

	it('a second failure, apart from the first, says the page is out of date', () => {
		const { stale, clock } = watcher();
		stale.report();
		clock.now += 10_000;
		stale.report();
		expect(stale.stale).toBe(true);
	});

	it('the event of Vite and the rejected import of one miss count once', () => {
		const { stale, clock } = watcher();
		stale.report();
		clock.now += 50;
		stale.report();
		expect(stale.stale).toBe(false);
	});

	it('failures without a network prove nothing', () => {
		const { stale, clock } = watcher();
		clock.online = false;
		stale.report();
		clock.now += 10_000;
		stale.report();
		clock.now += 10_000;
		stale.report();
		expect(stale.stale).toBe(false);
	});

	it('a part fetched in between clears the earlier miss', () => {
		const { stale, clock } = watcher();
		stale.report();
		stale.recovered();
		clock.now += 10_000;
		stale.report();
		expect(stale.stale).toBe(false);
	});

	it('listens to vite:preloadError, and stops when told to', () => {
		const { stale, clock } = watcher();
		const target = new EventTarget();
		const stop = stale.listen(target);
		target.dispatchEvent(new Event('vite:preloadError'));
		clock.now += 10_000;
		target.dispatchEvent(new Event('vite:preloadError'));
		expect(stale.stale).toBe(true);

		const other = watcher();
		const quiet = new EventTarget();
		other.stale.listen(quiet)();
		quiet.dispatchEvent(new Event('vite:preloadError'));
		other.clock.now += 10_000;
		quiet.dispatchEvent(new Event('vite:preloadError'));
		expect(other.stale.stale).toBe(false);
		stop();
	});
});
