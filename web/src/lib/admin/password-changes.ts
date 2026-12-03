/*
 * What the Save bar counts on Administration > Security > Passwords (#307),
 * as a pure decision. Ticking "Follow the directory's rule" is one change:
 * the accounts' rule shown then is the directory's, a consequence of the
 * tick, not a change of its own.
 */

/** Which parts of the page differ from what is saved. */
export interface PasswordRuleChanges {
	accounts: boolean;
	links: boolean;
	flagOutsideRule: boolean;
	followDirectory: boolean;
}

/** The number of changes; `following`: the draft follows the directory's rule. */
export function passwordChangeCount(changes: PasswordRuleChanges, following: boolean): number {
	let n = 0;
	if (changes.accounts && !following) n++;
	if (changes.links) n++;
	if (changes.flagOutsideRule) n++;
	if (changes.followDirectory) n++;
	return n;
}
