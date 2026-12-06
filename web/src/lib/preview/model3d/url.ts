/*
 * Where the files a glTF names are fetched from. Pure, except the blob made
 * from a `data:` URI. A glTF never makes the page fetch another address: a
 * `data:` URI is decoded here into a `blob:` URL (the page's own data), a
 * relative path goes to the server's route of files next to the model, and
 * anything else (http:, https:, //host, file:, "..") is refused and counted
 * as missing.
 */

/** At most 4 segments and 1 024 bytes, as the server's route takes them. */
const MAX_SEGMENTS = 4;
const MAX_PATH_BYTES = 1024;

/** A URL that fails without a request: what a refused URI is changed into. */
export const REFUSED_URL = 'about:invalid#orrby-refused';

/** The path of a file next to the model, decoded and checked; null when refused. */
export function relatedPath(uri: string): string | null {
	if (/^[a-z][a-z0-9+.-]*:/i.test(uri) || uri.startsWith('//')) return null;
	let path: string;
	try {
		path = decodeURIComponent(uri.split(/[?#]/)[0]);
	} catch {
		return null;
	}
	if (path === '' || path.startsWith('/') || /[\\:\0]/.test(path)) return null;
	// "./textures/a.png" is the same file as "textures/a.png" (some exporters write it):
	// the "." segments go, and the server's route never sees one.
	const segments = path.split('/').filter((s) => s !== '.');
	if (segments.length === 0 || segments.length > MAX_SEGMENTS) return null;
	if (segments.some((s) => s === '' || s === '..')) return null;
	path = segments.join('/');
	if (new TextEncoder().encode(path).length > MAX_PATH_BYTES) return null;
	return path;
}

export type UriDecision =
	{ kind: 'data' } | { kind: 'blob' } | { kind: 'related'; path: string } | { kind: 'refused' };

/**
 * What becomes of a URI the loader asks for. `blob:` URLs are the loader's
 * own (the pictures inside a .glb) or ours (a decoded `data:` URI).
 */
export function decideUri(uri: string): UriDecision {
	if (/^data:/i.test(uri)) return { kind: 'data' };
	if (/^blob:/i.test(uri)) return { kind: 'blob' };
	const path = relatedPath(uri);
	return path === null ? { kind: 'refused' } : { kind: 'related', path };
}

/** The bytes and type of a `data:` URI; null when it is not one. */
export function decodeDataUri(uri: string): { type: string; bytes: Uint8Array } | null {
	const match = /^data:([^,]*?)(;base64)?,(.*)$/is.exec(uri);
	if (!match) return null;
	const type = match[1] || 'application/octet-stream';
	try {
		if (match[2]) {
			const text = atob(match[3]);
			const bytes = new Uint8Array(text.length);
			for (let i = 0; i < text.length; i++) bytes[i] = text.charCodeAt(i);
			return { type, bytes };
		}
		return { type, bytes: new TextEncoder().encode(decodeURIComponent(match[3])) };
	} catch {
		return null;
	}
}

/**
 * The URL modifier given to three's LoadingManager. It makes and remembers
 * the `blob:` URLs (to revoke them when the view closes) and counts what it
 * refused.
 */
export function createUrlModifier(related: ((path: string) => string) | null): {
	modify: (url: string) => string;
	refused: () => number;
	revoke: () => void;
} {
	const made: string[] = [];
	let refused = 0;
	// Set by revoke(): a load still running after the view closed makes no blob: URL nobody revokes.
	let closed = false;
	return {
		modify(url) {
			if (closed) return REFUSED_URL;
			const decision = decideUri(url);
			switch (decision.kind) {
				case 'blob':
					return url;
				case 'data': {
					const data = decodeDataUri(url);
					if (!data) break;
					const blob = URL.createObjectURL(
						new Blob([data.bytes as Uint8Array<ArrayBuffer>], { type: data.type })
					);
					made.push(blob);
					return blob;
				}
				case 'related':
					if (related) return related(decision.path);
					break;
			}
			refused++;
			return REFUSED_URL;
		},
		refused: () => refused,
		revoke() {
			closed = true;
			for (const url of made.splice(0)) URL.revokeObjectURL(url);
		}
	};
}
