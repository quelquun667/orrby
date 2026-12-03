import { toast } from 'svelte-sonner';
import type { AddedAddon } from '#lib/api/types.ts';
import { err_network } from '#lib/paraglide/messages.js';

/*
 * When "Convert..." is in the menu of a file or of a selection. This file is
 * part of the opening (the explorer's menus import it): keep it tiny and
 * free of imports other than types. The dialog (its own chunk) asks the
 * server which conversions fit; this only decides whether to offer to ask.
 */

/** The most files one request converts (internal/addons/convert/http.go). */
export const MAX_FILES = 100;

type Family = 'image' | 'video' | 'audio';

/** The kinds of picture the server reads (actions/image.go); the server stays the judge. */
const PICTURES = /^image\/(jpeg|png|webp|gif|bmp|tiff)$/;

/** The family of a media type as the conversions see it, null when none reads it. */
export function familyOf(mime: string): Family | null {
	const type = mime.split(';', 1)[0].trim().toLowerCase();
	if (PICTURES.test(type)) return 'image';
	if (type.startsWith('video/')) return 'video';
	// A sound already in MP3 is never offered: it would only lose quality.
	if (type.startsWith('audio/') && type !== 'audio/mpeg' && type !== 'audio/mp3') return 'audio';
	return null;
}

/** The Convert component is added and running (not waiting for the Tools service). */
export function convertReady(added: readonly AddedAddon[]): boolean {
	return added.some((addon) => addon.id === 'convert' && addon.state === 'added');
}

/**
 * Whether the menu of these entries offers "Convert...": the component runs,
 * every entry is a file of one family (a selection of pictures and videos is
 * refused by the server as `mixed`, so it is not offered).
 */
export function canOfferConvert(
	entries: readonly { kind: string; mime: string }[],
	added: readonly AddedAddon[]
): boolean {
	if (entries.length === 0 || !convertReady(added)) return false;
	if (entries.some((entry) => entry.kind === 'folder')) return false;
	const first = familyOf(entries[0].mime);
	return first !== null && entries.every((entry) => familyOf(entry.mime) === first);
}

/** "Convert...": opens the dialog, whose code is fetched only now. */
export async function startConvert(
	entries: readonly { id: string; name: string }[]
): Promise<void> {
	try {
		const { openConvertDialog } = await import('./open.ts');
		await openConvertDialog(entries.map(({ id, name }) => ({ id, name })));
	} catch {
		// The code could not be fetched: the network dropped or the page is out of date.
		toast.error(err_network());
	}
}
