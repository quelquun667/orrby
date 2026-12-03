/**
 * Splits a wait in seconds (the `Retry-After` of a 429, up to 900) into whole
 * minutes and the seconds left, for a countdown like "14 min 32 s".
 */
export function waitParts(totalSeconds: number): { minutes: number; seconds: number } {
	const total = Math.max(0, Math.ceil(totalSeconds));
	return { minutes: Math.floor(total / 60), seconds: total % 60 };
}
