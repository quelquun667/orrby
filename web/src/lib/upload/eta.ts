/*
 * The time left for a whole upload (every file of the queue), shown in the
 * panel's header. Sending many small files costs a fixed time per file (its
 * requests, the server finishing it) on top of its bytes: a time counted
 * from the bytes alone would promise a folder of 1,000 photos far too soon.
 * Two rates are measured over a sliding window, bytes per second and files
 * per second, and the slower of the two forecasts wins.
 *
 * Pure: the caller gives the time, so tests drive a fake clock.
 */

/** How far back the rates look (ms): long enough to cover several files. */
export const ETA_WINDOW_MS = 20_000;

/** Nothing is shown before this much measuring (ms). */
export const ETA_WARMUP_MS = 4_000;

/** The shown value changes at most this often (ms), so it does not jump on every file. */
export const ETA_REFRESH_MS = 2_000;

/** How much of the gap to a new forecast is taken at each refresh (0 to 1). */
export const ETA_SMOOTHING = 0.35;

/** Where the whole upload stands at one moment. */
export interface EtaInput {
	now: number;
	/** Bytes that arrived, files done counted whole. */
	bytesDone: number;
	/** Files done. */
	filesDone: number;
	/** Bytes still to send. */
	bytesLeft: number;
	/** Files still to finish (queued or running). */
	filesLeft: number;
	/** Something is being sent: false while everything is paused or waiting. */
	moving: boolean;
}

interface Sample {
	time: number;
	bytes: number;
	files: number;
}

export interface EtaState {
	samples: readonly Sample[];
	/** Seconds left as shown, null while unknown. */
	shown: number | null;
	/** When `shown` was set. */
	shownAt: number;
}

export const ETA_START: EtaState = { samples: [], shown: null, shownAt: 0 };

/** The forecast in seconds from the window's rates, null while it cannot be told. */
export function forecast(
	samples: readonly Sample[],
	bytesLeft: number,
	filesLeft: number
): number | null {
	const first = samples[0];
	const last = samples.at(-1);
	if (!first || !last) return null;
	const seconds = (last.time - first.time) / 1000;
	if (seconds * 1000 < ETA_WARMUP_MS) return null;
	const byteRate = (last.bytes - first.bytes) / seconds;
	const fileRate = (last.files - first.files) / seconds;
	let left = 0;
	let known = false;
	if (bytesLeft > 0 && byteRate > 0) {
		left = Math.max(left, bytesLeft / byteRate);
		known = true;
	}
	// One big file finishes no file for a long while: the bytes alone tell then.
	if (filesLeft > 0 && fileRate > 0) {
		left = Math.max(left, filesLeft / fileRate);
		known = true;
	}
	return known ? left : null;
}

/** The next state after one look at the upload; `shown` is what the panel says. */
export function stepEta(state: EtaState, input: EtaInput): EtaState {
	if (input.filesLeft === 0) return ETA_START;
	// A pause is not slowness: measure again from the restart.
	if (!input.moving) return ETA_START;
	let samples = state.samples;
	const last = samples.at(-1);
	// Fewer bytes than before: a file started over, or a row was cleared. Start again.
	if (
		last &&
		(input.bytesDone < last.bytes || input.filesDone < last.files || input.now < last.time)
	) {
		samples = [];
	}
	const oldest = input.now - ETA_WINDOW_MS;
	const kept = samples.filter(
		(sample, i) => i === samples.length - 1 || samples[i + 1].time > oldest
	);
	const next = [...kept, { time: input.now, bytes: input.bytesDone, files: input.filesDone }];
	if (samples.length === 0) return { samples: next, shown: null, shownAt: input.now };
	if (state.shown !== null && input.now - state.shownAt < ETA_REFRESH_MS) {
		return { samples: next, shown: state.shown, shownAt: state.shownAt };
	}
	const fresh = forecast(next, input.bytesLeft, input.filesLeft);
	if (fresh === null) return { samples: next, shown: state.shown, shownAt: state.shownAt };
	if (state.shown === null) return { samples: next, shown: fresh, shownAt: input.now };
	// The shown value counts down, and moves part of the way to the new forecast.
	const projected = Math.max(0, state.shown - (input.now - state.shownAt) / 1000);
	return {
		samples: next,
		shown: projected + ETA_SMOOTHING * (fresh - projected),
		shownAt: input.now
	};
}
