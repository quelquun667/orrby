import { formatBytes, formatExactDate, formatRelativeTime } from '#lib/i18n/format.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import {
	file_type_archive,
	file_type_code,
	file_type_document,
	file_type_folder,
	file_type_image,
	file_type_model,
	file_type_sheet,
	file_type_video,
	items_count
} from '#lib/paraglide/messages.js';
import type { FileEntry } from './model.ts';

/** "PDF document", "Image HEIC", "Folder": the type as a sentence. */
export function typeLabel(entry: FileEntry): string {
	const format = { format: entry.format };
	switch (entry.kind) {
		case 'folder':
			return file_type_folder();
		case 'pdf':
		case 'doc':
			return file_type_document(format);
		case 'image':
			return file_type_image(format);
		case 'video':
			return file_type_video(format);
		case 'code':
			return file_type_code(format);
		case 'sheet':
			return file_type_sheet(format);
		case 'archive':
			return file_type_archive(format);
		case 'model':
			return file_type_model(format);
	}
}

/** The size of a file, or the number of items of a folder. */
export function infoLabel(entry: FileEntry): string {
	if (entry.kind === 'folder') return items_count({ count: entry.itemCount ?? 0 });
	return formatBytes(entry.bytes, getLocale());
}

/** The size column: an em dash for a folder. */
export function sizeLabel(entry: FileEntry): string {
	return entry.kind === 'folder' ? '—' : formatBytes(entry.bytes, getLocale());
}

/** "—" for no date: a passage shows none (#321). */
export function relativeDate(date: Date | null, now: Date): string {
	return date ? formatRelativeTime(date, now, getLocale()) : '—';
}

/** "—" for no date: a passage shows none (#321). */
export function exactDate(date: Date | null): string {
	return date ? formatExactDate(date, getLocale()) : '—';
}

/** Where an entry of a collection is: its space ("My files" for a personal one), then its folders. */
export function placeLabel(
	place: { spaceKind: string; spaceName: string; path: readonly { name: string }[] },
	myFiles: string
): string {
	const space = place.spaceKind === 'personal' ? myFiles : place.spaceName;
	return [space, ...place.path.map((p) => p.name)].join(' / ');
}
