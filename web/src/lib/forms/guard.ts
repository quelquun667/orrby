/*
 * The leave guard, as pure decisions. Nothing about rights or settings is
 * applied before "Save": while changes are pending, leaving the page asks
 * first (a three button dialog), and closing or reloading the tab triggers
 * the browser's own warning. While a save runs, a way out waits for its end
 * instead (#156): the save may be sending what the person is about to leave.
 */

/** How SvelteKit says a navigation started (`beforeNavigate`'s `type`). */
export type NavigationType = 'enter' | 'form' | 'leave' | 'link' | 'goto' | 'popstate';

export type LeaveDecision =
	/** Go on, nothing is lost. */
	| 'allow'
	/** Cancel the navigation and ask: save and leave, leave without saving, or stay. */
	| 'ask'
	/** A save is running: cancel the navigation and hold it until the save ends (#156). */
	| 'wait';

/**
 * What to do when the person starts a navigation. `leave` is the tab closing
 * or the page reloading: the page cannot show its own dialog there, the
 * browser's `beforeunload` warning does it, so the guard lets it through.
 * `sameScreen` is a change of hash or query on the page that is already open.
 */
export function leaveDecision(input: {
	pending: number;
	saving?: boolean;
	type: NavigationType;
	sameScreen?: boolean;
}): LeaveDecision {
	if (input.pending <= 0 && !input.saving) return 'allow';
	if (input.type === 'leave') return 'allow';
	if (input.sameScreen) return 'allow';
	return input.saving ? 'wait' : 'ask';
}

/**
 * True when the browser must warn before the tab is closed or reloaded: while
 * something is pending, and while a save runs even when its changes already
 * left the list (the answer of the server is not in yet).
 */
export function shouldWarnOnUnload(pending: number, saving = false): boolean {
	return pending > 0 || saving;
}

/**
 * When the save a way out waited for ends: on to the target when nothing is
 * left pending and the save was not refused; stay when something is, or when
 * it was refused (shown on the page, even if the refusal emptied the list); drop it
 * when the session expired meanwhile, because the sign-in screen wins.
 */
export function afterWait(input: {
	pendingLeft: number;
	signedIn: boolean;
	/** What the save said (`pending.whenSaved`): false when it was refused, even if the refusal emptied the list. */
	saved?: boolean;
}): 'leave' | 'stay' | 'drop' {
	if (!input.signedIn) return 'drop';
	if (input.saved === false) return 'stay';
	return afterSave(input.pendingLeft);
}

/**
 * After "Save and leave": the person goes on to the original target only when
 * nothing is left pending. Changes that failed stay on the page, with their
 * message, instead of being lost silently.
 */
export function afterSave(pendingLeft: number): 'leave' | 'stay' {
	return pendingLeft <= 0 ? 'leave' : 'stay';
}

/**
 * Where a navigation held back by a guard was going. `url` is null when the
 * router has none to give (a back button to a page outside the app). `delta`
 * is how far a back or forward button was going in the history, and null for
 * a link: the way on is then a step in the history, not a page added to it.
 */
export type HeldBack = { url: URL | null; delta: number | null };

/** What to remember of a navigation the guard cancels, so that "leave" can carry on with it. */
export function heldBack(navigation: {
	type: NavigationType;
	to?: { url: URL } | null;
	delta?: number;
}): HeldBack {
	return {
		url: navigation.to?.url ?? null,
		delta: navigation.type === 'popstate' ? (navigation.delta ?? null) : null
	};
}

/**
 * After the guard let the person go: on to the held-back destination. A back
 * or forward button goes on by the same step in the history, so the next press
 * of the button goes to the page before, not to this one; the page it was going
 * to may even be outside the app, with no URL to give. A link goes by `goto`.
 * `go` and `goto` are given by the caller (the router and the history).
 */
export async function goOnTo(
	target: HeldBack | null,
	go: { history: (delta: number) => void; goto: (url: URL) => Promise<unknown> | void }
): Promise<void> {
	if (!target) return;
	if (target.delta) go.history(target.delta);
	else if (target.url) await go.goto(target.url);
}
