/*
 * The leave guard, as pure decisions. Nothing about rights or settings is
 * applied before "Save": while changes are pending, leaving the page asks
 * first (a three button dialog), and closing or reloading the tab triggers
 * the browser's own warning.
 */

/** How SvelteKit says a navigation started (`beforeNavigate`'s `type`). */
export type NavigationType = 'enter' | 'form' | 'leave' | 'link' | 'goto' | 'popstate';

export type LeaveDecision =
	/** Go on, nothing is lost. */
	| 'allow'
	/** Cancel the navigation and ask: save and leave, leave without saving, or stay. */
	| 'ask';

/**
 * What to do when the person starts a navigation. `leave` is the tab closing
 * or the page reloading: the page cannot show its own dialog there, the
 * browser's `beforeunload` warning does it, so the guard lets it through.
 * `sameScreen` is a change of hash or query on the page that is already open.
 */
export function leaveDecision(input: {
	pending: number;
	type: NavigationType;
	sameScreen?: boolean;
}): LeaveDecision {
	if (input.pending <= 0) return 'allow';
	if (input.type === 'leave') return 'allow';
	if (input.sameScreen) return 'allow';
	return 'ask';
}

/** True when the browser must warn before the tab is closed or reloaded. */
export function shouldWarnOnUnload(pending: number): boolean {
	return pending > 0;
}

/**
 * After "Save and leave": the person goes on to the original target only when
 * nothing is left pending. Changes that failed stay on the page, with their
 * message, instead of being lost silently.
 */
export function afterSave(pendingLeft: number): 'leave' | 'stay' {
	return pendingLeft <= 0 ? 'leave' : 'stay';
}
