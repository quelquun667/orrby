/**
 * What a rendered Markdown file may point to. Pure, so it is unit-tested.
 *
 * A Markdown file is written by anyone who can put a file in a folder, and
 * read by everyone it is shared with: its links and images are untrusted.
 * A link keeps its address only for `http`, `https` and `mailto`. An image is
 * never fetched from another server (the CSP refuses it, and the reader does
 * not even try): it becomes a link. Only an image that sits in the same
 * folder as the Markdown file is shown, through the API.
 */

/** The protocols a link of a rendered file may open. */
const LINK_PROTOCOLS = new Set(['http:', 'https:', 'mailto:']);

/** The protocols of an image shown as a link instead of being loaded. */
const REMOTE_IMAGE_PROTOCOLS = new Set(['http:', 'https:']);

/** True for an address that names its own protocol ("https:", "javascript:", "data:"). */
function hasProtocol(raw: string): boolean {
	return /^[a-z][a-z0-9+.-]*:/i.test(raw);
}

/**
 * The address a link opens, normalised by the URL parser, or null when the
 * link must not be followed: another protocol (`javascript:`, `data:`,
 * `file:`, `vbscript:`), an address relative to the app (it would open a
 * page of Orrby instead of a file), or one that does not parse.
 */
export function linkHref(raw: string): string | null {
	const value = raw.trim();
	if (!hasProtocol(value) || !URL.canParse(value)) return null;
	const url = new URL(value);
	return LINK_PROTOCOLS.has(url.protocol) ? url.href : null;
}

/** Where the source of an image leads. */
export type ImageSource =
	/** On another server: never loaded, shown as a link to `href`. */
	| { kind: 'remote'; href: string }
	/** A file of the same folder, by its name: shown if it is there and an image. */
	| { kind: 'sibling'; name: string }
	/** Anything else (`data:`, `javascript:`, another folder): only the alt text is shown. */
	| { kind: 'none' };

const NONE: ImageSource = { kind: 'none' };

/**
 * Sorts the source of an image. "photo.png", "./photo.png" and
 * "my%20photo.png" name a file of the same folder; "../photo.png",
 * "pictures/photo.png" and "/photo.png" leave it and are not shown.
 */
export function imageSource(raw: string): ImageSource {
	const value = raw.trim();
	if (value === '') return NONE;
	if (hasProtocol(value)) {
		if (!URL.canParse(value)) return NONE;
		const url = new URL(value);
		return REMOTE_IMAGE_PROTOCOLS.has(url.protocol) ? { kind: 'remote', href: url.href } : NONE;
	}
	// "//host/a.png" (and "\\host\a.png", which the URL parser reads the same
	// way) is on another server, with the protocol of the page.
	if (/^[/\\]{2}/.test(value)) {
		const href = `https:${value.replaceAll('\\', '/')}`;
		return URL.canParse(href) ? { kind: 'remote', href: new URL(href).href } : NONE;
	}
	const path = value.split(/[?#]/)[0].replace(/^\.\//, '');
	let name: string;
	try {
		name = decodeURIComponent(path);
	} catch {
		return NONE;
	}
	if (name === '' || name === '.' || name === '..' || /[/\\]/.test(name)) return NONE;
	return { kind: 'sibling', name };
}
