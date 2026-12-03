import { connection } from './online.svelte.ts';
import { serverRunsThisVersion } from './version-check.ts';

/** The server's answer: true, the same build as this tab; false, another one; null, no answer. */
export type VersionCheck = () => Promise<boolean | null>;

/**
 * Detects a tab that outlived an Orrby update. After an update the hashed
 * files under `_app/` of the old build are gone: a part of the page that is
 * fetched late (a dialog, the viewer, the upload engine) cannot be loaded any
 * more, however often it is tried. One failure can be the network; a second
 * one while the network is there says the page is out of date, and the
 * person is told, with a button. Nothing reloads by itself: an upload in
 * progress must never be cut by a page that decides alone.
 *
 * The network can look present and still fail (Orrby restarting, a Wi-Fi
 * that drops for a moment): once the banner is up, the server is asked which
 * build it serves. The same build as this tab takes the banner back; another
 * one, or no answer after a few tries, leaves it.
 */
export class StaleVersion {
	/** Two failures this close are one: Vite's event and the rejected import report the same miss. */
	static readonly SAME_MISS_MS = 1000;
	/** Failures that make the page out of date. */
	static readonly LIMIT = 2;
	/** How many times the server is asked for its build, and the pause between two asks. */
	static readonly CHECKS = 6;
	static readonly CHECK_EVERY_MS = 10_000;

	/** The page is out of date: show the banner. */
	stale = $state(false);

	#failures = 0;
	#lastAt = Number.NEGATIVE_INFINITY;
	/** Bumped each time the banner goes up: an older round of asks stops. */
	#round = 0;
	readonly #online: () => boolean;
	readonly #now: () => number;
	readonly #check: VersionCheck;
	readonly #wait: (ms: number) => Promise<void>;

	constructor(
		online: () => boolean = () => connection.online,
		now: () => number = () => Date.now(),
		check: VersionCheck = () => Promise.resolve(null),
		wait: (ms: number) => Promise<void> = (ms) => new Promise((done) => setTimeout(done, ms))
	) {
		this.#online = online;
		this.#now = now;
		this.#check = check;
		this.#wait = wait;
	}

	/** A part of the page could not be fetched. Without a network that proves nothing. */
	report(): void {
		if (!this.#online()) return;
		const at = this.#now();
		if (at - this.#lastAt < StaleVersion.SAME_MISS_MS) return;
		this.#lastAt = at;
		this.#failures++;
		if (this.#failures >= StaleVersion.LIMIT && !this.stale) {
			this.stale = true;
			void this.#confirm(++this.#round);
		}
	}

	/** Asks the server for its build until it answers; its build being this tab's takes the banner back. */
	async #confirm(round: number): Promise<void> {
		for (let ask = 0; ask < StaleVersion.CHECKS; ask++) {
			if (ask > 0) await this.#wait(StaleVersion.CHECK_EVERY_MS);
			if (!this.stale || round !== this.#round) return;
			const same = await this.#check();
			if (!this.stale || round !== this.#round) return;
			if (same === false) return;
			if (same === true) {
				this.stale = false;
				this.#failures = 0;
				return;
			}
		}
	}

	/** A part of the page was fetched: the files are there, so earlier misses were the network. */
	recovered(): void {
		this.#failures = 0;
	}

	/** Listens to Vite's `vite:preloadError`; returns the function that stops. */
	listen(target: EventTarget): () => void {
		const onMiss = () => this.report();
		target.addEventListener('vite:preloadError', onMiss);
		return () => target.removeEventListener('vite:preloadError', onMiss);
	}
}

export const staleVersion = new StaleVersion(undefined, undefined, () => serverRunsThisVersion());
