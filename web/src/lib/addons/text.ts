import { formatBytes } from '#lib/i18n/format.ts';
import { getLocale } from '#lib/i18n/locale.ts';
import * as m from '#lib/paraglide/messages.js';

/*
 * The texts the server names by message key (`nameKey`, `descriptionKey`,
 * the labels of the removal counts and its warnings). Only the
 * Administration > Components page imports this file: a lookup by name
 * keeps every message of the app, so it must stay out of the opening.
 */

type Message = (params?: Record<string, string | number>, options?: { locale?: string }) => string;
const messages = m as unknown as Record<string, Message | undefined>;

/** The text of a message key; `fallback` when this version of the app does not know it. */
export function textOf(
	key: string,
	fallback: string,
	params?: Record<string, string | number>,
	options?: { locale?: string }
): string {
	return messages[key]?.(params, options) ?? fallback;
}

/**
 * The text of a count of the removal dialog ("214 notes"); an unknown key shows
 * "key: 214". A key ending in `_bytes` counts bytes: its message takes `{size}`,
 * the readable size ("38 MB").
 */
export function countText(labelKey: string, count: number): string {
	if (labelKey.endsWith('_bytes')) {
		const size = formatBytes(count, getLocale());
		return textOf(labelKey, `${labelKey}: ${size}`, { size });
	}
	return textOf(labelKey, `${labelKey}: ${count}`, { count });
}
