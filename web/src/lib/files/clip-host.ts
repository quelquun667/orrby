/*
 * The app layout's door to the explorer's clipboard (#98). Copy, Cut and Paste
 * act only on the explorer's pages, so their code (clip-events.ts, the
 * clipboard, the copy, and the writing of names to the computer's clipboard)
 * comes with the explorer's, not with the first screen: clip-events.ts sets
 * `events` when it loads, and the layout, which listens to the keys and to the
 * browser's copy, cut and paste events, calls through it. Before that, nothing
 * is held and nothing is on screen to copy, so there is nothing to do.
 */

/** What the layout hands over, once it has checked that the event is the explorer's. */
export interface ClipEvents {
	/** Ctrl+C on the list: holds the items it acts on (and writes their names). */
	copyKey(): void;
	/** Ctrl+X on the list: the same, for a move. */
	cutKey(): void;
	/** The browser's own copy or cut event: holds the items, names written with the event. */
	clipboardOut(event: ClipboardEvent, cut: boolean): void;
	/** The browser's paste event: the computer's files, or what Orrby holds. */
	paste(event: ClipboardEvent): void;
	/** Escape with nothing picked: gives up a cut. True when there was one. */
	dropCut(): boolean;
	/** The session ended: nothing stays held. */
	clear(): void;
}

export const clipHost: { events: ClipEvents | null } = { events: null };
