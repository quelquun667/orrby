/*
 * Speed and time left of an upload, from the progress events it sends.
 */

/** Measures the speed over the last few seconds, so it does not jump on every chunk. */
export class SpeedMeter {
	readonly #windowMs: number;
	#samples: { time: number; loaded: number }[] = [];

	constructor(windowMs = 5000) {
		this.#windowMs = windowMs;
	}

	/** Records that `loaded` bytes had arrived at `time` (ms). */
	add(time: number, loaded: number): void {
		const last = this.#samples.at(-1);
		// Going backwards means the upload restarted: forget the old samples.
		if (last && (loaded < last.loaded || time < last.time)) this.#samples = [];
		this.#samples.push({ time, loaded });
		const oldest = time - this.#windowMs;
		while (this.#samples.length > 2 && this.#samples[0].time < oldest) this.#samples.shift();
	}

	/** Bytes per second, 0 until two samples at least half a second apart exist. */
	get speed(): number {
		const first = this.#samples[0];
		const last = this.#samples.at(-1);
		if (!first || !last) return 0;
		const seconds = (last.time - first.time) / 1000;
		return seconds >= 0.5 ? (last.loaded - first.loaded) / seconds : 0;
	}

	reset(): void {
		this.#samples = [];
	}
}

/** Whole seconds left at this speed, or null while the speed is unknown. */
export function secondsLeft(total: number, loaded: number, speed: number): number | null {
	if (loaded >= total) return 0;
	if (!(speed > 0)) return null;
	return Math.ceil((total - loaded) / speed);
}

/** Splits seconds into the parts the interface shows: "45 s", "3 min", "1 h 5 min". */
export function splitDuration(seconds: number): {
	hours: number;
	minutes: number;
	seconds: number;
} {
	const total = Math.max(0, Math.ceil(seconds));
	if (total < 60) return { hours: 0, minutes: 0, seconds: total };
	// From a minute up, round up to the minute: seconds would only flicker.
	const minutes = Math.ceil(total / 60);
	return { hours: Math.floor(minutes / 60), minutes: minutes % 60, seconds: 0 };
}
