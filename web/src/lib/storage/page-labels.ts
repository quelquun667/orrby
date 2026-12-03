import { resolve } from '$app/paths';
import type { FileCategory, StorageAge } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';

/** The address of the Storage page, of one space when `space` is given (else the personal one). */
export function storageHref(space?: number): string {
	const base = resolve('/(app)/storage');
	return space === undefined ? base : `${base}?space=${space}`;
}

/** The layers of the bar and the legend: the colors of the home page's "Space" box. */
export const CATEGORY_COLORS: Record<FileCategory, string> = {
	image: '#8a63d2',
	video: '#d6407a',
	audio: '#1f8a65',
	document: '#9e6d00',
	archive: '#3a6fd8',
	other: '#5d7285',
	trash: '#a3aebe'
};

export const CATEGORY_LABELS: Record<FileCategory, () => string> = {
	image: m.home_cat_image,
	video: m.home_cat_video,
	audio: m.home_cat_audio,
	document: m.home_cat_document,
	archive: m.home_cat_archive,
	other: m.home_cat_other,
	trash: m.home_cat_trash
};

export const AGE_LABELS: Record<StorageAge, () => string> = {
	'1y': m.stp_old_1y,
	'2y': m.stp_old_2y,
	'5y': m.stp_old_5y
};
