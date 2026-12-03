import { toast } from 'svelte-sonner';
import type { AddedAddon } from '#lib/api/types.ts';
import { err_network } from '#lib/paraglide/messages.js';

/*
 * When "Send to..." is in the menu of a file. This file is part of the
 * opening (the explorer's menus import it): keep it tiny and free of imports
 * other than types and these two. The dialog (its own chunk) lists the devices.
 */

/** The most files one "Send to..." takes (one request each). */
export const MAX_FILES = 20;

/** The Devices component is added and running. */
export function devicesReady(added: readonly AddedAddon[]): boolean {
	return added.some((addon) => addon.id === 'devices' && addon.state === 'added');
}

/** Whether the menu of these entries offers "Send to...": the component runs, and every entry is a file. */
export function canOfferSendTo(
	entries: readonly { kind: string }[],
	added: readonly AddedAddon[]
): boolean {
	return (
		entries.length > 0 &&
		entries.length <= MAX_FILES &&
		devicesReady(added) &&
		entries.every((entry) => entry.kind !== 'folder')
	);
}

/** "Send to...": opens the dialog, whose code is fetched only now. */
export async function startSendTo(entries: readonly { id: string; name: string }[]): Promise<void> {
	try {
		const { openSendToDialog } = await import('./send-to.ts');
		await openSendToDialog(entries);
	} catch {
		// The code could not be fetched: the network dropped or the page is out of date.
		toast.error(err_network());
	}
}
