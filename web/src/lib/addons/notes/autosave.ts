/*
 * The automatic saving of one note: what the person types is held for
 * `delay` ms after the last key, then sent in one PATCH. One request at a
 * time; what is typed while it runs goes in the next one. A failure keeps
 * the text, shows it, and tries again by itself with growing waits, except
 * when the server refused the content (a 4xx answer other than 408 and
 * 429: trying the same thing again cannot work), which waits for the person.
 */
import { ApiError } from '#lib/api/client.ts';
import type { Note, NoteInput } from './types';

export type SaveState = 'idle' | 'saving' | 'saved' | 'failed';

export interface SaverOptions {
	save: (patch: NoteInput) => Promise<Note>;
	/** `retrying` is true on a failure that will be tried again by itself. */
	/** `error` is the failure behind a `failed` state. */
	onState: (state: SaveState, retrying: boolean, error?: unknown) => void;
	onSaved: (note: Note) => void;
	/** The wait after the last keystroke; 800 ms by default. */
	delay?: number;
	/** The waits before each new try after a failure; the last one repeats. */
	retryDelays?: readonly number[];
}

/** An error worth another try: the network, a timeout, a busy or broken server. */
export function isTransient(error: unknown): boolean {
	if (!(error instanceof ApiError)) return true;
	return (
		error.status === 0 || error.status === 408 || error.status === 429 || error.status >= 500
	);
}

export class NoteSaver {
	#options: SaverOptions;
	#patch: NoteInput = {};
	#timer: ReturnType<typeof setTimeout> | null = null;
	#inflight: Promise<void> | null = null;
	#failures = 0;
	#disposed = false;

	constructor(options: SaverOptions) {
		this.#options = options;
	}

	/** True while something typed is not saved yet (waiting, sending, or failed). */
	get pending(): boolean {
		return this.#inflight !== null || Object.keys(this.#patch).length > 0;
	}

	/** Adds `patch` to what is waiting; `immediate` sends it now (a pin, a notebook), otherwise after the delay. */
	push(patch: NoteInput, immediate = false) {
		this.#patch = { ...this.#patch, ...patch };
		this.#failures = 0;
		this.#emit('saving', false);
		this.#schedule(immediate ? 0 : (this.#options.delay ?? 800));
	}

	/** Sends what is waiting now (a new try by hand). */
	flush(): Promise<void> {
		this.#clear();
		return this.#send();
	}

	/** The person leaves: one last send, silently; a failure is retried a few times in the background. */
	dispose() {
		this.#disposed = true;
		this.#clear();
		if (Object.keys(this.#patch).length > 0 && this.#inflight === null) void this.#send();
	}

	/** The note is gone (deleted): what waits is dropped and nothing more is sent. */
	discard() {
		this.#disposed = true;
		this.#clear();
		this.#patch = {};
	}

	#clear() {
		if (this.#timer !== null) clearTimeout(this.#timer);
		this.#timer = null;
	}

	#schedule(wait: number) {
		this.#clear();
		this.#timer = setTimeout(() => {
			this.#timer = null;
			void this.#send();
		}, wait);
	}

	async #send(): Promise<void> {
		if (this.#inflight) return this.#inflight;
		if (Object.keys(this.#patch).length === 0) return;
		const sent = this.#patch;
		this.#patch = {};
		this.#emit('saving', false);
		const run = (async () => {
			try {
				const note = await this.#options.save(sent);
				this.#failures = 0;
				if (!this.#disposed) this.#options.onSaved(note);
			} catch (error) {
				// What was typed since is newer than what failed.
				this.#patch = { ...sent, ...this.#patch };
				this.#failures++;
				const retry = isTransient(error) && (!this.#disposed || this.#failures <= 5);
				this.#emit('failed', retry, error);
				if (retry) {
					const waits = this.#options.retryDelays ?? [3000, 6000, 12000, 30000];
					this.#schedule(waits[Math.min(this.#failures - 1, waits.length - 1)]);
				}
			}
		})();
		this.#inflight = run;
		await run;
		this.#inflight = null;
		if (Object.keys(this.#patch).length === 0) this.#emit('saved', false);
		// Typed while the request ran, and no timer left to send it.
		else if (this.#timer === null && this.#failures === 0) this.#schedule(0);
	}

	#emit(state: SaveState, retrying: boolean, error?: unknown) {
		if (!this.#disposed) this.#options.onState(state, retrying, error);
	}
}
