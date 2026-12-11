import type { Answer, Conflict } from './conflicts.ts';

/*
 * The question "this name is taken: replace, keep both or skip?", one
 * conflict at a time. `ask` opens the dialog and waits for the answer; the
 * dialog (ConflictDialog.svelte) calls `answer`. Focus goes back to what had
 * it when the first question opened.
 */

export interface ConflictQuestion {
	conflict: Conflict;
	/** How many conflicts of this upload come after this one. */
	remaining: number;
	/** An upload, a move in the explorer (move.ts) or a copy (copy.ts): the dialog's words follow. */
	kind: 'upload' | 'move' | 'copy';
}

class ConflictPrompt {
	current = $state<ConflictQuestion | null>(null);
	/** What had the focus when the question opened, to give it back. */
	opener: HTMLElement | null = null;
	#resolve: ((answer: Answer) => void) | null = null;

	ask(
		conflict: Conflict,
		remaining: number,
		kind: 'upload' | 'move' | 'copy' = 'upload',
		opener?: HTMLElement | null
	): Promise<Answer> {
		if (this.current === null && typeof document !== 'undefined') {
			// A move that closed its own dialog first gives the element that opened it.
			const active = opener ?? document.activeElement;
			this.opener = active instanceof HTMLElement && active !== document.body ? active : null;
		}
		// A question still open is skipped, so nothing waits for ever.
		this.#resolve?.({ choice: 'skip', all: false });
		return new Promise((resolve) => {
			this.#resolve = resolve;
			this.current = { conflict, remaining, kind };
		});
	}

	answer(answer: Answer): void {
		const resolve = this.#resolve;
		this.#resolve = null;
		this.current = null;
		resolve?.(answer);
	}
}

export const conflictPrompt = new ConflictPrompt();
