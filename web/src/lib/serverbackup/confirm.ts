/*
 * Whether the last confirmation of the session still holds. A file of its own so
 * the client (part of the opening) does not carry `rules.ts`, the words and forms of
 * the backup screens (scripts/js-budget.mjs).
 */

/**
 * How long the confirmation must still hold for a download to start without
 * asking: the form or the link reaches the server a moment later, and the
 * session's `until` is by the server's clock.
 */
export const CONFIRM_MARGIN_MS = 60_000;

/** The session's last confirmation (`MeResponse.confirm.until`) still holds, with the margin, at `now`. Pure. */
export function confirmationHolds(until: string | null, now: number): boolean {
	if (!until) return false;
	const at = Date.parse(until);
	return Number.isFinite(at) && at - now > CONFIRM_MARGIN_MS;
}
