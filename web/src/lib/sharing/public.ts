/*
 * What the visitor's page of a link decides from a file's type: how to preview
 * it. Pure, so the choice is tested without a browser.
 */

export type PreviewKind = 'image' | 'video' | 'audio' | 'text' | 'none';

/** A text bigger than this is not read into the page (the download is offered). */
export const PUBLIC_TEXT_MAX = 1024 * 1024;

/** What the browser can show for a file of this type; `none` offers the download. */
export function previewKindOf(mime: string, name: string, size: number): PreviewKind {
	const type = mime.toLowerCase();
	// SVG can carry script: the visitor gets the download, never a page-embedded picture of it.
	if (type === 'image/svg+xml' || name.toLowerCase().endsWith('.svg')) return 'none';
	if (type.startsWith('image/')) return 'image';
	if (type.startsWith('video/')) return 'video';
	if (type.startsWith('audio/')) return 'audio';
	// A PDF is not framed: the server forbids framing (X-Frame-Options DENY) and the content route is sandboxed.
	if (
		(type.startsWith('text/') && type !== 'text/html') ||
		type === 'application/json' ||
		/\.(txt|md|log|csv|json|ya?ml|toml|ini)$/i.test(name)
	) {
		return size <= PUBLIC_TEXT_MAX ? 'text' : 'none';
	}
	return 'none';
}
