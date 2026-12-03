import BellIcon from '@lucide/svelte/icons/bell';
import CalendarDaysIcon from '@lucide/svelte/icons/calendar-days';
import NotebookPenIcon from '@lucide/svelte/icons/notebook-pen';
import PuzzleIcon from '@lucide/svelte/icons/puzzle';
import type { Component } from 'svelte';

export type AddonIcon = Component<{ class?: string; 'aria-hidden'?: 'true' }>;

/*
 * The Lucide icons an addon's menu entry may name (`icon` of AddonMenuEntry).
 * Importing every Lucide icon would weigh the opening down, so an addon that
 * needs a new one adds it here.
 */
const ICONS: Record<string, AddonIcon> = {
	bell: BellIcon,
	'calendar-days': CalendarDaysIcon,
	'notebook-pen': NotebookPenIcon,
	puzzle: PuzzleIcon
};

/** The icon for a name the server sent; an unknown name shows a puzzle piece. */
export function addonIcon(name: string): AddonIcon {
	return ICONS[name] ?? PuzzleIcon;
}
