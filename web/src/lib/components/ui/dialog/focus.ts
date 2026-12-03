/** What a person can reach with Tab, in a dialog. */
const CONTROLS =
	'button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), a[href], [tabindex]:not([tabindex="-1"])';

// :disabled, not [disabled]: a field cut off by a <fieldset disabled> carries
// no attribute, and focus() on it does nothing (the dialog of a locked share
// link, #329).

/** Puts the focus on the first control of the open dialog, or on the dialog itself. */
export function focusFirstOpenControl(): void {
	const content = document.querySelector<HTMLElement>(
		'[data-slot="dialog-content"][data-state="open"]'
	);
	(content?.querySelector<HTMLElement>(CONTROLS) ?? content)?.focus();
}

/**
 * `onOpenAutoFocus` for a dialog with no control of its own to start on:
 * the focus goes to its first control, in reading order, rather than to the
 * dialog box. Giving the choice to the browser is not enough: it depends on
 * layout, and the dialog would open with the focus on nothing useful.
 */
export function focusFirstControl(event: Event): void {
	event.preventDefault();
	focusFirstOpenControl();
}
