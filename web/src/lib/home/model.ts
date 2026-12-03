import type { FileCategory, HomeDisk, HomeResponse, HomeUsage } from '#lib/api/types.ts';

/*
 * The pure part of the home page: which state to show, how much room the
 * box stands for, how thick each layer is and how far it lifts. The
 * components only draw what these return.
 */

/** What the home page shows. */
export type HomeView = 'loading' | 'error' | 'empty' | 'ready';

/** Loading and error come first; a first launch (no file anywhere) is "empty". */
export function homeView(
	status: 'loading' | 'error' | 'ready',
	data: HomeResponse | null
): HomeView {
	if (status !== 'ready' || data === null) return status === 'error' ? 'error' : 'loading';
	// A space whose figure is unknown (null) is not known to be empty.
	const nothing =
		data.usage.usedBytes === 0 &&
		data.recent.length === 0 &&
		data.spaces.every((space) => space.usedBytes === 0);
	return nothing ? 'empty' : 'ready';
}

/**
 * The room the glass box stands for. With a quota: the quota. Without one,
 * on a local disk: what is used plus what the disk still has free, since
 * that is what the person could still fill. On S3 (no disk): none, the box
 * has no glass.
 */
export interface Capacity {
	source: 'quota' | 'disk' | 'none';
	/** Bytes the glass stands for; null without glass. */
	bytes: number | null;
	/** What is left; null when unknown. Never below 0. */
	freeBytes: number | null;
	/** Bytes beyond the quota; 0 within it. */
	overBytes: number;
}

export function capacityOf(usage: HomeUsage, disk: HomeDisk | null): Capacity {
	const used = Math.max(0, usage.usedBytes);
	if (usage.quotaBytes !== null) {
		const quota = Math.max(0, usage.quotaBytes);
		return {
			source: 'quota',
			bytes: quota,
			freeBytes: Math.max(0, quota - used),
			overBytes: Math.max(0, used - quota)
		};
	}
	if (disk !== null) {
		const free = Math.max(0, disk.freeBytes);
		return { source: 'disk', bytes: used + free, freeBytes: free, overBytes: 0 };
	}
	return { source: 'none', bytes: null, freeBytes: null, overBytes: 0 };
}

/** A layer as drawn: its thickness and where its bottom sits, in px. */
export interface Layer<Id extends string = string> {
	id: Id;
	bytes: number;
	height: number;
	/** Height of its bottom above the base plate, before any lift. */
	bottom: number;
}

export interface Stack<Id extends string = string> {
	layers: Layer<Id>[];
	/** Height of the glass box; null without glass. */
	glassHeight: number | null;
	/** Total height of the layers, gaps included. */
	stackHeight: number;
}

export interface StackOptions {
	/** The height the largest of the glass and the layers takes. */
	maxPx: number;
	/** A layer that holds something is never thinner, so it can be hovered. */
	minPx: number;
	/** The gap between two layers. */
	gapPx: number;
}

export const STACK: StackOptions = { maxPx: 150, minPx: 6, gapPx: 3 };

/**
 * Stacks the non-empty entries bottom to top, each as thick as its share.
 * The scale fits the larger of the capacity and what is stored into maxPx:
 * a quota that is passed shows the layers rising out of the glass.
 */
export function stackLayers<Id extends string>(
	entries: readonly { id: Id; bytes: number }[],
	capacity: number | null,
	options: StackOptions = STACK
): Stack<Id> {
	const kept = entries.filter((entry) => entry.bytes > 0);
	const total = kept.reduce((sum, entry) => sum + entry.bytes, 0);
	const room = Math.max(total, capacity ?? 0);
	const scale = room > 0 ? options.maxPx / room : 0;
	let bottom = 0;
	const layers = kept.map((entry) => {
		const height = Math.max(options.minPx, Math.round(entry.bytes * scale));
		const layer = { id: entry.id, bytes: entry.bytes, height, bottom };
		bottom += height + options.gapPx;
		return layer;
	});
	const stackHeight = layers.length ? bottom - options.gapPx : 0;
	const glassHeight =
		capacity === null || capacity <= 0
			? null
			: Math.max(Math.round(capacity * scale), options.minPx) + options.gapPx * 2;
	return { layers, glassHeight, stackHeight };
}

/**
 * The legend's order, and the box's seen from above: the largest first, the
 * empty ones last. Equal sizes keep the order they came in (the sort is stable).
 */
export function legendOrder<Row extends { bytes: number }>(rows: readonly Row[]): Row[] {
	return rows.toSorted((a, b) => Math.max(0, b.bytes) - Math.max(0, a.bytes));
}

/**
 * The order stackLayers is fed, bottom to top: the legend's order upside down
 * without the empty rows, so the largest layer is on top and the first row of
 * the legend is the top layer of the box.
 */
export function stackOrder<Row extends { bytes: number }>(rows: readonly Row[]): Row[] {
	return legendOrder(rows)
		.filter((row) => row.bytes > 0)
		.reverse();
}

/** How high a layer rises: the active one by `lift`, those above it out of its way. */
export function liftOf(index: number, active: number, lift = 16, reduced = false): number {
	if (reduced || active < 0) return 0;
	if (index === active) return lift;
	return index > active ? lift * 3 : 0;
}

/** The box's angles, in degrees. */
export interface Rotation {
	/** Turn around the vertical axis. */
	turn: number;
	/** Tilt towards the viewer, kept between TILT_MIN and TILT_MAX. */
	tilt: number;
}

/** Facing the viewer and a little from above, as the validated mock-up shows it. */
export const ROTATION_START: Rotation = { turn: 0, tilt: 58 };
const TILT_MIN = 38;
const TILT_MAX = 72;

/** The box after a drag of (dx, dy) px from `from`; with reduced motion it never moves. */
export function dragRotation(from: Rotation, dx: number, dy: number, reduced: boolean): Rotation {
	if (reduced) return ROTATION_START;
	return {
		turn: from.turn + dx * 0.5,
		tilt: Math.max(TILT_MIN, Math.min(TILT_MAX, from.tilt - dy * 0.25))
	};
}

/** The CSS transform of the box. */
export function boxTransform(rotation: Rotation): string {
	return `rotateX(${round1(rotation.tilt)}deg) rotateZ(${round1(rotation.turn)}deg)`;
}

function round1(value: number): number {
	return Math.round(value * 10) / 10;
}

/** A share in [0, 1]; 0 when the whole is empty. */
export function shareOf(part: number, whole: number): number {
	return whole > 0 ? Math.max(0, part) / whole : 0;
}

const DOCUMENT_TYPES = new Set([
	'application/pdf',
	'application/rtf',
	'application/epub+zip',
	'application/msword',
	'application/vnd.ms-excel',
	'application/vnd.ms-powerpoint',
	'application/json',
	'application/xml',
	'application/x-yaml',
	'application/toml',
	'application/sql',
	'application/javascript',
	'application/x-sh'
]);
const ARCHIVE_TYPES = new Set([
	'application/zip',
	'application/gzip',
	'application/x-gzip',
	'application/x-tar',
	'application/x-7z-compressed',
	'application/vnd.rar',
	'application/x-rar-compressed',
	'application/x-bzip2',
	'application/x-xz',
	'application/zstd'
]);

/** The category of a live file, as the server counts it (internal/api/home.go); used by the mock. */
export function categoryOfMime(mime: string): Exclude<FileCategory, 'trash'> {
	const type = mime.split(';')[0]?.trim().toLowerCase() ?? '';
	if (type.startsWith('image/')) return 'image';
	if (type.startsWith('video/')) return 'video';
	if (type.startsWith('audio/')) return 'audio';
	if (
		type.startsWith('text/') ||
		DOCUMENT_TYPES.has(type) ||
		type.startsWith('application/vnd.openxmlformats-officedocument.') ||
		type.startsWith('application/vnd.oasis.opendocument.')
	) {
		return 'document';
	}
	return ARCHIVE_TYPES.has(type) ? 'archive' : 'other';
}
