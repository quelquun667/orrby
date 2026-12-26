import { afterSave } from './guard.ts';

/*
 * The meeting point of a screen that holds pending changes and the things
 * that must know about them: the save bar and the leave guard. The screen
 * registers a source (how many changes, how to save them, how to drop them)
 * while it is open; one source at a time, because one screen is open at a time.
 */

export interface PendingSource {
	/** The number of changes not saved yet. */
	readonly count: number;
	/**
	 * Applies the changes. Whatever fails stays pending, so `count` tells how it
	 * went; a refusal may also empty the list (the page read it again and the
	 * change is gone), so a source that can be refused says `false` then: the
	 * person must see the message, whatever `count` says. Nothing (or `true`)
	 * means the save was not refused.
	 */
	save(): Promise<boolean | void>;
	/** Drops every change. */
	discard(): void;
	/**
	 * 1.13.0: what the changes are, in a few words ("Sync every (minutes)"),
	 * for the bar to name them. Optional: a page without it shows the count
	 * only. Never a secret's value.
	 */
	readonly detail?: string;
}

/** What leaving the page does, once the person has answered. */
export type LeaveAction = () => Promise<void> | void;

class PendingChanges {
	#source = $state.raw<PendingSource | null>(null);
	/** A save is running. */
	saving = $state(false);
	/**
	 * A save is running but waits for the person (a confirmation window is
	 * open): nothing goes to the server yet, so the bar shows no wheel.
	 */
	askingPerson = $state(false);
	/** Goes up each time something asks the save bar to draw the eye (see `nudge`). */
	nudges = $state(0);
	/** From the top of the save bar to the bottom of the window, in px; 0 while it is not shown. The toasts sit above it. */
	barRoom = $state(0);
	/** True while an approved way out runs, so the leave guard does not ask a second time. */
	leaving = false;
	/** An action that leaves the page (signing out), waiting for the person's answer. */
	#waiting = $state.raw<LeaveAction | null>(null);
	/** The save that runs now, so that a way out can wait for its end (#156). True when it all went through. */
	#running: Promise<boolean> | null = null;

	get waiting(): LeaveAction | null {
		return this.#waiting;
	}

	get count(): number {
		return this.#source?.count ?? 0;
	}

	/** 1.13.0: the names of what changed, when the source gives them ('' otherwise: the bar shows the count only). */
	get detail(): string {
		return this.#source?.detail?.trim() ?? '';
	}

	/** Takes the place of the current source; the returned function gives it back. */
	register(source: PendingSource): () => void {
		this.#source = source;
		return () => {
			if (this.#source === source) {
				this.#source = null;
				this.saving = false;
				this.askingPerson = false;
			}
		};
	}

	/**
	 * Saves. Returns true when the source did not refuse and nothing is left
	 * pending afterwards. Nothing to save is saved; a save already running is not
	 * ours to answer for (false).
	 */
	async save(): Promise<boolean> {
		const source = this.#source;
		if (!source) return true;
		if (this.saving) return false;
		this.saving = true;
		const run = (async () => {
			let refused: boolean;
			try {
				refused = (await source.save()) === false;
			} finally {
				this.saving = false;
				this.askingPerson = false;
			}
			return !refused && afterSave(source.count) === 'leave';
		})();
		this.#running = run;
		try {
			return await run;
		} finally {
			if (this.#running === run) this.#running = null;
		}
	}

	/**
	 * Resolves when the save that runs now ends (at once when none runs):
	 * true when the source did not refuse and nothing is left pending. A save
	 * that threw counts as not done.
	 */
	whenSaved(): Promise<boolean> {
		return (this.#running ?? Promise.resolve(false)).catch(() => false);
	}

	discard(): void {
		this.#source?.discard();
	}

	/**
	 * A change was just added to the pending list from a dialog: the save bar
	 * draws the eye for a moment, so the person sees that it is not done yet.
	 */
	nudge(): void {
		this.nudges++;
	}

	/**
	 * Runs an action that makes the person leave the page (signing out) once
	 * the pending changes are dealt with. With nothing pending it runs at once;
	 * otherwise the leave guard asks first, and the action only runs on "Save
	 * and leave" (when everything was saved) or "Leave without saving".
	 * "Stay" never runs it. While a save runs, the action waits for its end
	 * even with nothing left on the list (#156).
	 */
	askBeforeLeaving(action: LeaveAction): void {
		if (this.count <= 0 && !this.saving) void action();
		else this.#waiting = action;
	}

	/** The guard's answer to a waiting action: run it or drop it. */
	settleWaiting(run: boolean): LeaveAction | null {
		const action = this.#waiting;
		this.#waiting = null;
		return run ? action : null;
	}

	/** The session is over: what is pending is lost, passwords included. */
	abandon(): void {
		this.#waiting = null;
		this.#source?.discard();
	}
}

export const pending = new PendingChanges();

/** Room the toasts keep under them, in px: above the save bar when it shows (sonner's own defaults otherwise). */
export function toastOffsets(barRoom: number): {
	offset: { bottom: number } | undefined;
	mobileOffset: { bottom: number } | undefined;
} {
	if (!(barRoom > 0)) return { offset: undefined, mobileOffset: undefined };
	const bottom = Math.round(barRoom) + 12;
	return { offset: { bottom }, mobileOffset: { bottom } };
}

/**
 * The bottom, in px, of a panel fixed at the bottom of the window (base when
 * nothing is in the way): above the save bar when it shows, so that the
 * panel never hides Save.
 */
export function clearOfSaveBar(base: number, barRoom: number): number {
	if (!(barRoom > 0)) return base;
	return Math.max(base, Math.round(barRoom) + 12);
}
