import { toast } from 'svelte-sonner';
import {
	files_action_unavailable,
	toast_coming_soon,
	upload_folder_empty,
	upload_folder_flat
} from '#lib/paraglide/messages.js';
import { shell } from '#lib/shell/shell.svelte.ts';
import { staleVersion } from '#lib/shell/stale.svelte.ts';
import type { UploadItem, UploadTarget } from '#lib/upload/contract.ts';
import { itemsFromFiles } from './drop.ts';
import { isProvisional } from './explorer.svelte.ts';

/*
 * The gestures of `actions.ts` that the first screen offers (the Upload and
 * New folder buttons, the shortcuts of the layout, a drop on the breadcrumb).
 * The code behind them (the upload queue, the conflict questions, the move,
 * the viewer) is fetched when one of them is used, not with the first screen
 * (scripts/js-budget.mjs): this file only holds what runs at once, and loads
 * `actions.ts` for the rest. When that code cannot be fetched (the network
 * dropped, or the page is out of date) the gesture says so and does nothing.
 */

type Actions = typeof import('./actions.ts');

/** Lets go of the upload listeners; set once the first gesture has plugged them. */
let releaseUploadWatch: (() => void) | null = null;

/**
 * `actions.ts`, or null after telling the person it could not be fetched (not
 * told with `quiet`: the caller shows the reason itself). The first load also
 * plugs what the uploads bring to the screen, so an upload this gesture starts
 * is seen even if `UploadWatch` has not arrived yet.
 */
async function loadActions(options?: { quiet?: boolean }): Promise<Actions | null> {
	try {
		const actions = await import('./actions.ts');
		staleVersion.recovered();
		releaseUploadWatch ??= actions.holdUploadWatch();
		return actions;
	} catch {
		staleVersion.report();
		if (!options?.quiet) toast.error(files_action_unavailable());
		return null;
	}
}

/** The "New folder" gesture: the dialog asks the name. */
export function startCreateFolder(): void {
	shell.dialog = { kind: 'create' };
}

export function startRename(id: string): void {
	if (isProvisional(id)) return;
	shell.sheetOpen = false;
	shell.dialog = { kind: 'rename', id };
}

/** Puts entries in the trash, with the Undo toast (`actions.ts`, `trashMany`). */
export async function trashMany(ids: readonly string[]): Promise<void> {
	await (await loadActions())?.trashMany(ids);
}

/**
 * Moves entries into a folder (`actions.ts`, `moveTo`). Returns the reason in
 * words when the move fails, here also when its code could not be fetched.
 */
export async function moveTo(...args: Parameters<Actions['moveTo']>): Promise<string | null> {
	// Quiet: the reason is returned, and whoever asked shows it (once).
	const actions = await loadActions({ quiet: true });
	return actions ? actions.moveTo(...args) : files_action_unavailable();
}

/** Downloads entries as one zip (`actions.ts`, `downloadZip`). */
export async function downloadZip(ids: string[]): Promise<void> {
	await (await loadActions())?.downloadZip(ids);
}

/** Hands files to the upload queue (`actions.ts`, `sendFiles`). */
export async function sendFiles(
	items: UploadItem[],
	target?: UploadTarget | null,
	folders?: string[]
): Promise<void> {
	await (await loadActions())?.sendFiles(items, target, folders);
}

/**
 * The browser's file picker, then the queue: into `target`, or the folder on
 * screen when none is given. The picker opens at once, inside the gesture; the
 * code that sends the files is fetched after the choice.
 */
export function pickFilesTo(target?: UploadTarget | null): void {
	const input = document.createElement('input');
	input.type = 'file';
	input.multiple = true;
	input.onchange = () =>
		void loadActions().then((actions) => actions?.sendPicked(input.files ?? [], target));
	input.click();
}

/** The "Upload" button of the explorer: the folder on screen. */
export function pickFiles(): void {
	pickFilesTo();
}

/**
 * The browser's folder picker, then the queue: the folder is recreated inside
 * `target` (or the folder on screen) with everything under it, by the same path
 * as a dropped folder, so a name already used is asked about the same way.
 * The picker lists files only: a folder with nothing under it comes back as an
 * empty list, which is told rather than ignored. A browser without a folder
 * picker (some phones) opens a file picker instead: what comes back has no
 * folder in its paths. The files chosen are still sent, and the person is
 * told their folder was not.
 */
export function pickFolderTo(target?: UploadTarget | null): void {
	const input = document.createElement('input');
	input.type = 'file';
	input.webkitdirectory = true;
	input.onchange = () => {
		const picked = itemsFromFiles(input.files ?? []);
		if (picked.length === 0) {
			toast.message(upload_folder_empty());
			return;
		}
		if (!picked.some((item) => item.relativePath.includes('/'))) {
			toast.message(upload_folder_flat());
		}
		void sendFiles(picked, target);
	};
	input.click();
}

/** The "Upload a folder" entry of the explorer: the folder on screen. */
export function pickFolder(): void {
	pickFolderTo();
}

/** Actions with no backend yet (settings) only say so. */
export function comingSoon(): void {
	toast(toast_coming_soon());
}
