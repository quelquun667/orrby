/**
 * Copy text to the clipboard, also on a page served over plain HTTP.
 *
 * `navigator.clipboard` only exists in a secure context (HTTPS or localhost):
 * on `http://<ip>:8080` or `http://orrby.local` it is undefined. The fallback
 * is a hidden textarea and `document.execCommand('copy')`, which works there.
 * Resolves `false` only when both ways fail.
 */
export async function copyText(text: string): Promise<boolean> {
	if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
		try {
			await navigator.clipboard.writeText(text);
			return true;
		} catch {
			// Refused (permission, no focus): try the textarea way below.
		}
	}
	return copyWithTextarea(text);
}

const DIALOG = '[role="dialog"], [role="alertdialog"]';

/** Open and showing: a closed or hidden dialog left in the page cannot take the focus. */
function isShown(dialog: HTMLElement): boolean {
	if (dialog.getAttribute('data-state') === 'closed') return false;
	for (let node: HTMLElement | null = dialog; node; node = node.parentElement) {
		if (node.hidden || getComputedStyle(node).display === 'none') return false;
	}
	return dialog.getAttribute('aria-modal') === 'true' || dialog.getClientRects().length > 0;
}

/**
 * Where the textarea goes: inside the open dialog, if any. A focus trap
 * (bits-ui) refuses the focus to a field outside the dialog, so nothing would
 * be selected and nothing copied. Only a dialog that is open and showing
 * counts: with none, the textarea goes in the body.
 */
function copyHost(active: Element | null): HTMLElement {
	const own = active?.closest<HTMLElement>(DIALOG);
	if (own) return own;
	const shown = [...document.querySelectorAll<HTMLElement>(DIALOG)].filter(isShown);
	return shown.length > 0 ? shown[shown.length - 1] : document.body;
}

function copyWithTextarea(text: string): boolean {
	if (typeof document === 'undefined' || typeof document.execCommand !== 'function') {
		return false;
	}
	const active = document.activeElement instanceof HTMLElement ? document.activeElement : null;
	// The selection inside a field is not part of getSelection(): keep it by hand.
	const field =
		active instanceof HTMLInputElement || active instanceof HTMLTextAreaElement ? active : null;
	const kept = field
		? { start: field.selectionStart, end: field.selectionEnd, dir: field.selectionDirection }
		: null;
	const selection = document.getSelection();
	const ranges: Range[] = [];
	for (let i = 0; selection && i < selection.rangeCount; i++)
		ranges.push(selection.getRangeAt(i));

	const area = document.createElement('textarea');
	area.value = text;
	area.setAttribute('readonly', '');
	area.setAttribute('aria-hidden', 'true');
	area.tabIndex = -1;
	area.style.cssText =
		// 16px: Safari on iOS zooms the page when it focuses a field in a smaller font.
		'position:fixed;top:0;left:0;width:1px;height:1px;padding:0;border:0;opacity:0;pointer-events:none;font-size:16px';
	copyHost(active).appendChild(area);

	let ok: boolean;
	try {
		area.focus({ preventScroll: true });
		area.select();
		area.setSelectionRange(0, text.length);
		ok = document.execCommand('copy');
	} catch {
		ok = false;
	} finally {
		area.remove();
		if (active?.isConnected) {
			active.focus({ preventScroll: true });
			if (field && kept && kept.start !== null && kept.end !== null) {
				try {
					field.setSelectionRange(kept.start, kept.end, kept.dir ?? undefined);
				} catch {
					// Some input types have no selection.
				}
			}
		}
		if (selection) {
			selection.removeAllRanges();
			for (const range of ranges) selection.addRange(range);
		}
	}
	return ok;
}
