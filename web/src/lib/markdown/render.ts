/**
 * Markdown as safe HTML, for the viewer and, later, the Notes addon. Loaded
 * with `import()` only when a Markdown file is shown: micromark and its
 * extensions are a chunk of their own, never part of the opening.
 *
 * Two locks, one behind the other:
 * 1. micromark with the GFM extensions the reader needs (tables, task lists,
 *    strikethrough, bare links), raw HTML off: `<script>` in the file is text.
 *    The viewer runs it in a worker with a time and size limit (`offthread.ts`).
 * 2. Its output is parsed in an inert document (no script runs, no image is
 *    fetched there) and walked against an allowlist of the elements and
 *    attributes micromark writes. Anything else becomes plain text, every
 *    link is checked by `linkHref`, every image by `imageSource`, and only
 *    then are the nodes moved into the page.
 */
import { markdownHtml } from './html.ts';
import { markdownHtmlOffThread, startMarkdownWorker } from './offthread.ts';
import { imageSource, linkHref } from './urls.ts';

export interface RenderOptions {
	/**
	 * The address of the file of the same folder called `name`, when there is
	 * one, the reader may read it and it is an image; null otherwise. Only
	 * this address ever reaches an `<img>`.
	 */
	resolveImage(name: string): string | null;
	/** The text of an image that is not shown ("Image: {alt}"). */
	imageLabel(alt: string): string;
	/** The tooltip of a remote image shown as a link. */
	remoteImageTitle: string;
}

/**
 * The elements micromark writes with these extensions, and the attributes
 * each may keep. A Map, so that no key of Object's prototype ("constructor")
 * can pass for an allowed element.
 */
const ALLOWED = new Map<string, readonly string[]>([
	['a', ['href', 'title']],
	['blockquote', []],
	['br', []],
	['code', []],
	['del', []],
	['em', []],
	['h1', []],
	['h2', []],
	['h3', []],
	['h4', []],
	['h5', []],
	['h6', []],
	['hr', []],
	['img', ['src', 'alt', 'title']],
	['input', ['type', 'checked', 'disabled']],
	['li', []],
	['ol', ['start']],
	['p', []],
	['pre', []],
	['strong', []],
	['table', []],
	['tbody', []],
	['td', ['align']],
	['th', ['align']],
	['thead', []],
	['tr', []],
	['ul', []]
]);

const XHTML = 'http://www.w3.org/1999/xhtml';

/** The class of a remote image shown as a link, and of the text of an image not shown. */
export const REMOTE_IMAGE_CLASS = 'md-remote-image';
export const IMAGE_TEXT_CLASS = 'md-image-text';

export { markdownHtml };

/** The rendered `source`, as nodes of the page's document, ready to be put in it. */
export function renderMarkdown(source: string, options: RenderOptions): DocumentFragment {
	return sanitizeHtml(markdownHtml(source), options);
}

/**
 * The rendered `source`, as `renderMarkdown` makes it, but with micromark run
 * in a worker (see `offthread.ts`): a file built to freeze the parser leaves
 * the page responsive and rejects with `MarkdownTooHeavyError`.
 */
export async function renderMarkdownOffThread(
	source: string,
	options: RenderOptions,
	signal?: AbortSignal
): Promise<DocumentFragment> {
	const html = await markdownHtmlOffThread(source, { createWorker: startMarkdownWorker, signal });
	return sanitizeHtml(html, options);
}

/**
 * The second lock on its own: `html` reduced to the allowlist, as nodes of
 * the page's document. It holds even for HTML that micromark did not write.
 */
export function sanitizeHtml(html: string, options: RenderOptions): DocumentFragment {
	// A document made by DOMParser has no window: its scripts never run and
	// its images are never fetched, whatever it holds.
	const inert = new DOMParser().parseFromString(html, 'text/html');
	clean(inert.body, options);
	// The nodes are imported, never serialised and parsed again: what was
	// checked is exactly what reaches the page.
	const fragment = document.createDocumentFragment();
	for (const node of Array.from(inert.body.childNodes)) {
		fragment.append(document.importNode(node, true));
	}
	return fragment;
}

/** Walks `parent`'s children, keeping only what the allowlist names. */
function clean(parent: Element, options: RenderOptions): void {
	for (const node of Array.from(parent.childNodes)) {
		if (node.nodeType === node.TEXT_NODE) continue;
		if (node.nodeType !== node.ELEMENT_NODE) {
			node.remove(); // comments, processing instructions
			continue;
		}
		const element = node as Element;
		const tag = element.localName;
		const allowed = element.namespaceURI === XHTML ? ALLOWED.get(tag) : undefined;
		if (allowed === undefined) {
			element.replaceWith(element.ownerDocument.createTextNode(element.textContent ?? ''));
			continue;
		}
		for (const name of element.getAttributeNames()) {
			if (!allowed.includes(name)) element.removeAttribute(name);
		}
		if (tag === 'img') {
			cleanImage(element, options);
		} else if (tag === 'input') {
			if (element.getAttribute('type') === 'checkbox') element.setAttribute('disabled', '');
			else element.remove();
		} else {
			// The children first: a link unwrapped below hands them to its parent.
			clean(element, options);
			if (tag === 'a') cleanLink(element);
		}
	}
}

/** Keeps a link to an allowed address, opened in a new tab; unwraps any other. */
function cleanLink(link: Element): void {
	const href = linkHref(link.getAttribute('href') ?? '');
	if (href === null) {
		link.replaceWith(...Array.from(link.childNodes));
		return;
	}
	link.setAttribute('href', href);
	link.setAttribute('rel', 'noopener noreferrer');
	link.setAttribute('target', '_blank');
}

/** Shows an image of the same folder, turns a remote one into a link, and any other into text. */
function cleanImage(image: Element, options: RenderOptions): void {
	const doc = image.ownerDocument;
	const alt = image.getAttribute('alt') ?? '';
	const source = imageSource(image.getAttribute('src') ?? '');
	if (source.kind === 'sibling') {
		const src = options.resolveImage(source.name);
		if (src !== null) {
			image.setAttribute('src', src);
			image.setAttribute('loading', 'lazy');
			return;
		}
	}
	// Inside a link (a badge), a second link would nest: the text is enough.
	if (source.kind === 'remote' && image.closest('a') === null) {
		const link = doc.createElement('a');
		link.className = REMOTE_IMAGE_CLASS;
		link.setAttribute('href', source.href);
		link.setAttribute('rel', 'noopener noreferrer');
		link.setAttribute('target', '_blank');
		link.setAttribute('title', options.remoteImageTitle);
		link.textContent = options.imageLabel(alt || source.href);
		image.replaceWith(link);
		return;
	}
	if (alt === '') {
		image.remove();
		return;
	}
	const text = doc.createElement('span');
	text.className = IMAGE_TEXT_CLASS;
	text.textContent = options.imageLabel(alt);
	image.replaceWith(text);
}
