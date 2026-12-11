/**
 * Keyboard shortcuts of the app shell, as pure functions so they are tested
 * without a browser. Ctrl/Cmd+K opens the palette (search and commands), / puts
 * the cursor in the folder filter, Ctrl/Cmd+A selects every
 * file, I toggles the details, N makes a folder, U sends files, ? lists the
 * shortcuts; arrows move between files, F2 renames, Delete trashes and
 * Backspace goes up one folder (those four only from the file list). Ctrl/Cmd+C
 * and Ctrl/Cmd+X copy and cut the selection, never while text is selected on
 * the page (the browser copies that text). The Menu key and Shift+F10 are not
 * here: FileList opens the menu of the row, or of the empty list. Ctrl/Cmd+V is
 * not here either: only the browser's paste event carries the files (copy.ts).
 * None of them fires while typing in a field or while a dialog is open.
 */

export type ShellShortcut =
	| 'search'
	| 'filter'
	| 'details'
	| 'rename'
	| 'trash'
	| 'select-all'
	| 'copy'
	| 'cut'
	| 'clear-selection'
	| 'new-folder'
	| 'upload'
	| 'help'
	| 'parent'
	| 'up'
	| 'down'
	| 'left'
	| 'right';

export interface KeyLike {
	key: string;
	ctrlKey: boolean;
	metaKey: boolean;
	altKey: boolean;
	shiftKey: boolean;
	defaultPrevented?: boolean;
	target: EventTarget | { tagName?: string; isContentEditable?: boolean } | null;
	/** A modal dialog (or the phone drawer) is open somewhere on the page. */
	modalOpen?: boolean;
	/** Some text is selected on the page: Ctrl+C and Ctrl+X belong to the browser then. */
	textSelected?: boolean;
}

const TEXT_TAGS = new Set(['INPUT', 'TEXTAREA', 'SELECT']);

/** True when the key goes to a text field, where a letter is typing, not a shortcut. */
export function isTyping(target: KeyLike['target']): boolean {
	if (!target) return false;
	const { isContentEditable, tagName } = target as {
		tagName?: string;
		isContentEditable?: boolean;
	};
	return Boolean(isContentEditable) || TEXT_TAGS.has(tagName?.toUpperCase() ?? '');
}

/** True inside a dialog or a menu, where F2 and Delete belong to that control. */
export function inOverlay(target: KeyLike['target']): boolean {
	const closest = (target as { closest?: (selector: string) => unknown } | null)?.closest;
	return (
		typeof closest === 'function' &&
		closest.call(target, '[role="dialog"], [role="alertdialog"], [role="menu"]') !== null
	);
}

/**
 * True when F2 and Delete may act on the selected file: focus is in the file
 * list (a row), on the list itself (the region that takes the focus after a
 * click on its empty space, or when the row that had it is gone), or nowhere in
 * particular (the page body, as after a click on empty space or when a dialog
 * gives focus back). On the sidebar, a sort header or any other control the key
 * is not about the selection.
 */
export function inFileArea(target: KeyLike['target']): boolean {
	if (!target) return true;
	const { tagName, closest, hasAttribute } = target as {
		tagName?: string;
		closest?: (selector: string) => unknown;
		hasAttribute?: (name: string) => boolean;
	};
	const tag = tagName?.toUpperCase();
	if (tag === 'BODY' || tag === 'HTML') return true;
	// The list region itself only: a button inside it (the toolbar) is a control.
	if (typeof hasAttribute === 'function' && hasAttribute.call(target, 'data-file-list'))
		return true;
	return typeof closest === 'function' && closest.call(target, '[data-file-row]') !== null;
}

export function shortcutFor(event: KeyLike): ShellShortcut | null {
	if (event.defaultPrevented || event.modalOpen) return null;
	const key = event.key.toLowerCase();
	const command = (event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey;
	if (command && key === 'k') return 'search';
	if (event.altKey || isTyping(event.target) || inOverlay(event.target)) return null;
	if (command) {
		if (!inFileArea(event.target)) return null;
		if (key === 'a') return 'select-all';
		if (event.textSelected) return null;
		if (key === 'c') return 'copy';
		return key === 'x' ? 'cut' : null;
	}
	if (event.ctrlKey || event.metaKey) return null;
	// "?" is typed with Shift on most layouts, so Shift is allowed for it alone.
	if (event.key === '?') return 'help';
	if (event.key === '/' && !event.shiftKey) return 'filter';
	if (event.shiftKey) return null;
	if (key === 'i') return 'details';
	if (key === 'n') return 'new-folder';
	if (key === 'u') return 'upload';
	if (!inFileArea(event.target)) return null;
	switch (key) {
		case 'f2':
			return 'rename';
		case 'delete':
			return 'trash';
		case 'backspace':
			return 'parent';
		case 'escape':
			return 'clear-selection';
		case 'arrowup':
			return 'up';
		case 'arrowdown':
			return 'down';
		case 'arrowleft':
			return 'left';
		case 'arrowright':
			return 'right';
		default:
			return null;
	}
}

/**
 * True when the browser's copy, cut or paste event is the explorer's to
 * handle: on the explorer, in the file area (not the sidebar), never in a
 * text field, a menu or a dialog (Ctrl+V pastes text there), and, for copy and
 * cut, never while text is selected on the page.
 */
export function clipboardEventApplies(state: {
	onExplorer: boolean;
	modalOpen: boolean;
	target: KeyLike['target'];
	/** Only for copy and cut: some text is selected on the page. */
	textSelected?: boolean;
}): boolean {
	return (
		state.onExplorer &&
		!state.modalOpen &&
		!isTyping(state.target) &&
		!inOverlay(state.target) &&
		inFileArea(state.target) &&
		!state.textSelected
	);
}

/**
 * The shortcuts that work on every page. The others act on the file list (the
 * details panel lives there too), so on the home page, the trash or the
 * administration they do nothing; Backspace there must not leave the page.
 */
const EVERYWHERE: ReadonlySet<ShellShortcut> = new Set<ShellShortcut>(['search', 'help']);

/** True when `shortcut` acts on the current page; `onExplorer` is true on a folder or space root. */
export function shortcutApplies(shortcut: ShellShortcut, onExplorer: boolean): boolean {
	return onExplorer || EVERYWHERE.has(shortcut);
}

/**
 * The row an arrow key moves to, or null when it goes nowhere. `index` is the
 * row that has the focus (-1 for none: the first key lands on the first row),
 * `columns` is 1 for a list, where left and right do nothing. The ends stop:
 * nothing wraps.
 */
export function arrowTarget(
	key: 'up' | 'down' | 'left' | 'right',
	index: number,
	count: number,
	columns: number
): number | null {
	if (count === 0) return null;
	if (index < 0) return key === 'up' || key === 'left' ? count - 1 : 0;
	const step = { up: -columns, down: columns, left: -1, right: 1 }[key];
	if (columns === 1 && (key === 'left' || key === 'right')) return null;
	const next = index + step;
	if (next < 0 || next >= count) return null;
	return next;
}

/** How many tiles a grid row holds, from the top of each tile (the tiles of a row share one). */
export function gridColumns(tops: readonly number[]): number {
	if (tops.length === 0) return 1;
	const count = tops.filter((top) => Math.abs(top - tops[0]) < 2).length;
	return Math.max(1, count);
}

/** Where the selection of a rename ends: the name without its extension ("report.pdf" gives 6). */
export function stemLength(name: string): number {
	const dot = name.lastIndexOf('.');
	return dot > 0 ? dot : name.length;
}

/** The hint shown in the home page's search field: "Ctrl K", or "⌘K" on Apple platforms. */
export function searchHint(platform: string): string {
	return /mac|iphone|ipad/i.test(platform) ? '⌘K' : 'Ctrl K';
}
