/**
 * The first lock on its own: Markdown to HTML with micromark, raw HTML and
 * unsafe protocols off. No DOM here, so that the worker of `worker.ts` runs it
 * away from the page (micromark takes seconds, even minutes, on some files a
 * few KiB long: deeply nested lists, long runs of emphasis).
 */
import { micromark } from 'micromark';
import {
	gfmAutolinkLiteral,
	gfmAutolinkLiteralHtml
} from 'micromark-extension-gfm-autolink-literal';
import { gfmStrikethrough, gfmStrikethroughHtml } from 'micromark-extension-gfm-strikethrough';
import { gfmTable, gfmTableHtml } from 'micromark-extension-gfm-table';
import { gfmTaskListItem, gfmTaskListItemHtml } from 'micromark-extension-gfm-task-list-item';

/** The HTML micromark writes for `source`: raw HTML and unsafe protocols stay off. */
export function markdownHtml(source: string): string {
	return micromark(source, {
		allowDangerousHtml: false,
		allowDangerousProtocol: false,
		extensions: [gfmAutolinkLiteral(), gfmStrikethrough(), gfmTable(), gfmTaskListItem()],
		htmlExtensions: [
			gfmAutolinkLiteralHtml(),
			gfmStrikethroughHtml(),
			gfmTableHtml(),
			gfmTaskListItemHtml()
		]
	});
}
