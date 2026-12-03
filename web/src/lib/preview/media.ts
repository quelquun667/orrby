/**
 * What a failing player means for the viewer. Pure, so it is unit-tested.
 *
 * `MediaError.code` is 1 (aborted by the user agent), 2 (network), 3 (decode)
 * or 4 (source not supported); 0 stands for "no error object". Only a network
 * error is worth a retry; the others mean this browser cannot play this file,
 * whatever the number of attempts, so the viewer offers the download.
 */
export type MediaFailure = 'unsupported' | 'network';

export function mediaFailure(code: number): MediaFailure {
	return code === 2 ? 'network' : 'unsupported';
}

/**
 * A file served as a video whose player reports no picture (width 0) but a
 * real duration holds only sound: it plays in the sound card. With no usable
 * duration either, nothing in it can be played.
 */
export function isSoundOnly(videoWidth: number, duration: number): boolean {
	return videoWidth === 0 && Number.isFinite(duration) && duration > 0;
}

/**
 * What a key does in the viewer. While a player has the focus, the arrows are
 * its own (seek 5 s, volume): the file changes with Page Up and Page Down
 * instead. Elsewhere the arrows change the file, and Page Up and Page Down are
 * left to the reader (a PDF scrolls with them).
 */
export function stepForKey(key: string, onPlayer: boolean): 'previous' | 'next' | null {
	if (onPlayer) {
		if (key === 'PageUp') return 'previous';
		if (key === 'PageDown') return 'next';
		return null;
	}
	if (key === 'ArrowLeft') return 'previous';
	if (key === 'ArrowRight') return 'next';
	return null;
}
