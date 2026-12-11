import { MediaQuery } from 'svelte/reactivity';

export type ViewMode = 'list' | 'grid';

/**
 * What the name dialog is doing: creating a folder, or renaming an entry.
 * `draft` reopens it with a name already typed and the reason it was refused
 * (the server's answer came after the dialog had closed).
 */
export type NameDialogState = ({ kind: 'create' } | { kind: 'rename'; id: string }) & {
	draft?: { name: string; error: string };
};

/**
 * The state of the app shell that is not about files: the layout (sidebar,
 * drawer, details), the view mode and the search field. A phone is under the
 * `md` breakpoint (768 px).
 */
class ShellState {
	readonly #phone = new MediaQuery('max-width: 767px', false);

	/** The desktop sidebar shrinks to its icons. */
	sidebarCollapsed = $state(false);
	/** The menu drawer of the phone. */
	drawerOpen = $state(false);
	/** The details panel of the desktop. */
	detailsOpen = $state(true);
	/** The details bottom sheet of the phone. */
	sheetOpen = $state(false);
	/** What the person chose; until then the view depends on the screen. */
	viewChoice = $state<ViewMode | null>(null);
	/** The phone's search field replaces the top bar while it is open. */
	searching = $state(false);
	searchInput = $state<HTMLInputElement | null>(null);
	dialog = $state<NameDialogState | null>(null);
	/** The list of keyboard shortcuts. */
	helpOpen = $state(false);
	/** The Ctrl+K palette (search and commands). */
	paletteOpen = $state(false);
	/**
	 * The "Move to..." dialog: the entry being moved, and what had the focus
	 * when it opened (given back after a question about a taken name, move.ts).
	 */
	moving = $state<{ id: string; ids?: readonly string[]; opener?: HTMLElement | null } | null>(
		null
	);

	get isPhone(): boolean {
		return this.#phone.current;
	}

	/** Grid on a phone, list on a desktop, unless the person picked one. */
	get view(): ViewMode {
		return this.viewChoice ?? (this.#phone.current ? 'grid' : 'list');
	}

	setView(view: ViewMode): void {
		this.viewChoice = view;
	}

	toggleView(): void {
		this.setView(this.view === 'grid' ? 'list' : 'grid');
	}

	toggleDetails(hasSelection: boolean): void {
		if (this.isPhone) {
			this.sheetOpen = hasSelection && !this.sheetOpen;
		} else {
			this.detailsOpen = !this.detailsOpen;
		}
	}

	openPalette(): void {
		this.paletteOpen = true;
	}

	/** Puts the cursor in the folder filter of the explorer (not the palette). */
	focusSearch(): void {
		if (this.isPhone) this.searching = true;
		this.searchInput?.focus();
		this.searchInput?.select();
	}
}

export const shell = new ShellState();
