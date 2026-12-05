/**
 * Which reader of the viewer shows a file, from its media type and its name.
 * Pure, so it is unit-tested. The media type comes from the server (detected
 * from the content); the extension only decides when the type says nothing.
 */

export type Reader =
	| 'image'
	| 'svg'
	| 'pdf'
	| 'text'
	| 'video'
	| 'audio'
	// `readerFor` never answers "markdown": it sorts files by what their
	// content is, and Markdown is text. `viewerReaderFor` picks it.
	| 'markdown'
	// The list of what a ZIP, TAR or TAR.GZ holds (GET /nodes/{id}/archive).
	| 'archive'
	// A 3D model: STL, OBJ, 3MF, glTF (model3d/).
	| 'model'
	| 'fallback';

import { modelFormat } from './model3d/format.ts';

/** The images a browser shows as they are; HEIC and the rest go to the fallback. */
const IMAGE_MIMES = new Set(['image/png', 'image/jpeg', 'image/gif', 'image/webp', 'image/avif']);

/**
 * The video and sound types browsers play, as the server sends them (and the
 * aliases that older files carry). Matroska and QuickTime are left out: most
 * of their files are not played, so they get the download card at once.
 */
const VIDEO_MIMES = new Set(['video/mp4', 'video/webm', 'video/ogg']);
const AUDIO_MIMES = new Set([
	'audio/mpeg',
	'audio/mp3',
	'audio/mp4',
	'audio/x-m4a',
	'audio/aac',
	'audio/ogg',
	'audio/opus',
	'audio/flac',
	'audio/x-flac',
	'audio/wav',
	'audio/wave',
	'audio/x-wav',
	'audio/webm'
]);

const IMAGE_EXTENSIONS = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp', 'avif']);

/** Extensions of files that are text, besides the ones that have a language. */
const TEXT_EXTENSIONS = new Set(['txt', 'log', 'csv', 'tsv', 'md', 'markdown', 'ini', 'conf']);

/** Application types that are text all the same. */
const TEXT_APPLICATION =
	/^application\/(json|ld\+json|x-ndjson|xml|javascript|x-javascript|x-sh|x-yaml|yaml|toml|sql|xhtml\+xml)$|\+(json|xml)$/;

/**
 * The archives the server lists, by type: the choice of `archive.Detect` on
 * the server. A gzip file is a TAR.GZ only by its name: a lone ".gz" holds
 * one file, not a list.
 */
const ZIP_MIMES = new Set(['application/zip', 'application/x-zip-compressed']);
const GZIP_MIMES = new Set(['application/gzip', 'application/x-gzip']);

function isTarGz(name: string): boolean {
	const lower = name.toLowerCase();
	return lower.endsWith('.tar.gz') || lower.endsWith('.tgz');
}

/** Types that say nothing about the content: the extension decides. */
const UNKNOWN_MIMES = new Set(['', 'application/octet-stream', 'binary/octet-stream']);

/** Names without an extension that are text all the same. */
const TEXT_NAMES = new Set(['makefile', 'dockerfile', 'license', 'readme']);

/** The lower-case extension of a name; "" for "Makefile" and ".bashrc". */
export function extension(name: string): string {
	const dot = name.lastIndexOf('.');
	return dot > 0 ? name.slice(dot + 1).toLowerCase() : '';
}

/** The media type without its parameters ("text/plain; charset=utf-8" is "text/plain"). */
function baseType(mime: string): string {
	return mime.split(';')[0].trim().toLowerCase();
}

/** The language of a file for the coloured text, by extension. */
export const LANGUAGE_BY_EXTENSION: Record<string, string> = {
	go: 'go',
	js: 'javascript',
	mjs: 'javascript',
	cjs: 'javascript',
	jsx: 'jsx',
	ts: 'typescript',
	mts: 'typescript',
	tsx: 'tsx',
	json: 'json',
	jsonc: 'jsonc',
	html: 'html',
	htm: 'html',
	css: 'css',
	scss: 'scss',
	md: 'markdown',
	markdown: 'markdown',
	py: 'python',
	rs: 'rust',
	c: 'c',
	h: 'c',
	cpp: 'cpp',
	cc: 'cpp',
	hpp: 'cpp',
	java: 'java',
	sh: 'shellscript',
	bash: 'shellscript',
	zsh: 'shellscript',
	yaml: 'yaml',
	yml: 'yaml',
	toml: 'toml',
	sql: 'sql',
	svelte: 'svelte',
	xml: 'xml',
	svg: 'xml',
	diff: 'diff',
	patch: 'diff',
	php: 'php',
	rb: 'ruby',
	lua: 'lua',
	kt: 'kotlin',
	swift: 'swift'
};

const LANGUAGE_BY_NAME: Record<string, string> = {
	makefile: 'make',
	dockerfile: 'docker'
};

/** The language of a file for the coloured text; "text" (no colour) when it has none. */
export function languageFor(name: string): string {
	return LANGUAGE_BY_NAME[name.toLowerCase()] ?? LANGUAGE_BY_EXTENSION[extension(name)] ?? 'text';
}

function textByName(name: string): boolean {
	const ext = extension(name);
	return (
		TEXT_EXTENSIONS.has(ext) ||
		ext in LANGUAGE_BY_EXTENSION ||
		TEXT_NAMES.has(name.toLowerCase())
	);
}

/**
 * The reader for a file. A type that is clearly something else (a zip named
 * ".txt") wins over the extension; "application/octet-stream" and an empty
 * type leave the extension to decide.
 */
export function readerFor(name: string, mime: string): Reader {
	const type = baseType(mime);
	const ext = extension(name);
	if (type === 'image/svg+xml' || (UNKNOWN_MIMES.has(type) && ext === 'svg')) return 'svg';
	if (IMAGE_MIMES.has(type)) return 'image';
	if (type === 'application/pdf') return 'pdf';
	if (VIDEO_MIMES.has(type)) return 'video';
	if (AUDIO_MIMES.has(type)) return 'audio';
	// Before the archive and text branches: a 3MF is a zip, a .stl, .obj or .gltf is often
	// text, and files stored before the server knew 3D carry those types.
	if (modelFormat(name, type)) return 'model';
	if (
		ZIP_MIMES.has(type) ||
		type === 'application/x-tar' ||
		(GZIP_MIMES.has(type) && isTarGz(name))
	) {
		return 'archive';
	}
	if (type.startsWith('text/') || TEXT_APPLICATION.test(type)) {
		// The server detects text for an SVG too: the extension picks the reader.
		return ext === 'svg' ? 'svg' : 'text';
	}
	if (UNKNOWN_MIMES.has(type)) {
		if (IMAGE_EXTENSIONS.has(ext)) return 'image';
		if (ext === 'pdf') return 'pdf';
		if (ext === 'zip' || ext === 'tar' || isTarGz(name)) return 'archive';
		if (textByName(name)) return 'text';
	}
	return 'fallback';
}

/** Extensions and types of Markdown files. */
const MARKDOWN_EXTENSIONS = new Set(['md', 'markdown']);
const MARKDOWN_MIMES = new Set(['text/markdown', 'text/x-markdown']);

/**
 * The reader the viewer opens: `readerFor`, except that a text file written
 * in Markdown (by its extension or its type) is shown rendered, its source a
 * switch away. A file that is not text keeps its reader whatever its name.
 */
export function viewerReaderFor(name: string, mime: string): Reader {
	const reader = readerFor(name, mime);
	if (reader !== 'text') return reader;
	const markdown = MARKDOWN_MIMES.has(baseType(mime)) || MARKDOWN_EXTENSIONS.has(extension(name));
	return markdown ? 'markdown' : 'text';
}

/** The files that the arrows walk through, in the order of the list: folders are skipped. */
export function previewable<T extends { kind: string }>(entries: readonly T[]): T[] {
	return entries.filter((entry) => entry.kind !== 'folder');
}

/** The ids on each side of `id` in a list; null at the edges (the walk does not wrap). */
export function neighbours(
	ids: readonly string[],
	id: string
): { previous: string | null; next: string | null } {
	const at = ids.indexOf(id);
	if (at === -1) return { previous: null, next: null };
	return { previous: ids[at - 1] ?? null, next: ids[at + 1] ?? null };
}
