import { toast } from 'svelte-sonner';
import { pending } from './pending.svelte.ts';

/** How long the notice stays: long enough to read a sentence with a verb to do. */
export const NOTICE_MS = 7000;

/**
 * A dialog just put a change on the pending list (a user to create, a space
 * to change): nothing is saved yet, and the save bar at the bottom of the
 * page is easy to miss. Say so in a toast and make the bar draw the eye. The
 * focus stays where the dialog left it.
 */
export function noticePending(text: string): void {
	toast(text, { duration: NOTICE_MS });
	pending.nudge();
}
