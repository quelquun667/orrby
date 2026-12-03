/*
 * What the shell needs to know of the time machine, kept apart from its
 * screens (a chunk loaded by the first click on the clock): whether the time
 * bar is open and which instant the list shows. This file is part of the
 * opening, so it stays tiny and imports nothing heavy.
 */
class TimeMachine {
	/** The time bar is open. */
	open = $state(false);
	/** The instant shown, in Unix seconds; null shows the present (the cursor is at its right end). */
	at = $state<number | null>(null);

	/** The list shows the past: everything that writes is off. */
	get past(): boolean {
		return this.open && this.at !== null;
	}

	toggle(): void {
		if (this.open) this.close();
		else this.open = true;
	}

	close(): void {
		this.open = false;
		this.at = null;
	}
}

export const timeMachine = new TimeMachine();
