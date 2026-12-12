import type {
	AddonImportResult,
	DataAddonId,
	ImportAddonReport,
	ImportFilesReport,
	ImportMode,
	ImportReport,
	ImportSimplified,
	ImportSkipped
} from './types.ts';

/*
 * The rules of "My data" without Svelte, the network or the words: the
 * passphrase as the server counts it, which buttons an import offers, which
 * file a component takes, and the reading of the summary a task carries.
 */

/** The fewest characters of a passphrase (internal/api/account_export.go, minExportPassphrase). */
export const MIN_PASSPHRASE = 12;

/**
 * The characters of a passphrase as the server counts them: after the spaces
 * at both ends are trimmed, and normalized (NFC), so that a letter and its
 * separate accent count once.
 */
export function passphraseLength(passphrase: string): number {
	return [...passphrase.trim().normalize('NFC')].length;
}

export type PassphraseProblem = 'too_short' | 'invalid' | 'mismatch';

/**
 * Why a passphrase and its confirmation cannot protect an archive yet, or
 * null. The server's own checks come first (control characters, only
 * invisible ones, too short), then the confirmation. Nothing is said about
 * an empty field: the button only waits.
 */
export function passphraseProblem(
	passphrase: string,
	confirmation: string
): PassphraseProblem | null {
	if (passphrase === '') return null;
	if (/\p{Cc}/u.test(passphrase)) return 'invalid';
	const visible = /[^\p{White_Space}\p{Zs}\p{Cf}]/u.test(passphrase);
	if (!visible || passphraseLength(passphrase) < MIN_PASSPHRASE) return 'too_short';
	if (confirmation !== '' && confirmation !== passphrase) return 'mismatch';
	return null;
}

/** True when the protected export may be asked: a good passphrase, confirmed. */
export function canExportProtected(passphrase: string, confirmation: string): boolean {
	return (
		passphrase !== '' &&
		confirmation === passphrase &&
		passphraseProblem(passphrase, confirmation) === null
	);
}

/** An archive of "All my data": `.zip`, or `.zip.age` once protected. */
export function isArchiveName(name: string): boolean {
	return /\.zip(\.age)?$/i.test(name);
}

/** An archive that ends with `.age` asks for its passphrase. */
export function archiveIsProtected(name: string): boolean {
	return /\.age$/i.test(name);
}

/** What an import offers: one button when there is nothing to merge with, else the two choices. */
export function modeChoices(hasData: boolean | null): ImportMode[] | 'single' {
	return hasData === false ? 'single' : ['merge', 'replace'];
}

/** The file a component takes (the `accept` of the picker) and the biggest it takes, in bytes. */
export const ADDON_FILES: Readonly<
	Record<DataAddonId, { accept: string; extension: string; maxBytes: number }>
> = {
	notes: { accept: '.zip,application/zip', extension: '.zip', maxBytes: 256 * 1024 ** 2 },
	calendar: { accept: '.ics,text/calendar', extension: '.ics', maxBytes: 32 * 1024 ** 2 },
	reminders: { accept: '.ics,text/calendar', extension: '.ics', maxBytes: 32 * 1024 ** 2 }
};

/** The `Content-Type` of the raw body: the server trusts the content, not this. */
export function contentTypeOf(addon: DataAddonId): string {
	return addon === 'notes' ? 'application/zip' : 'text/calendar';
}

/** True when the file has the extension the component takes. */
export function fileFitsAddon(addon: DataAddonId, name: string): boolean {
	return name.toLowerCase().endsWith(ADDON_FILES[addon].extension);
}

/** The components the person may import into: the ones that are added and running, in a fixed order. */
export function importableAddons(added: readonly { id: string; state: string }[]): DataAddonId[] {
	const running = new Set(added.filter((a) => a.state === 'added').map((a) => a.id));
	return (['notes', 'calendar', 'reminders'] as const).filter((id) => running.has(id));
}

const isRecord = (value: unknown): value is Record<string, unknown> =>
	typeof value === 'object' && value !== null && !Array.isArray(value);
const count = (value: unknown): number =>
	typeof value === 'number' && Number.isFinite(value) ? value : 0;
const text = (value: unknown): string => (typeof value === 'string' ? value : '');

function skippedOf(value: unknown): ImportSkipped[] {
	if (!Array.isArray(value)) return [];
	return value.filter(isRecord).map((e) => ({ name: text(e.name), reason: text(e.reason) }));
}

function simplifiedOf(value: unknown): ImportSimplified[] {
	if (!Array.isArray(value)) return [];
	return value.filter(isRecord).map((e) => ({
		name: text(e.name),
		lost: Array.isArray(e.lost) ? e.lost.filter((l): l is string => typeof l === 'string') : []
	}));
}

/** A component's counts and lists, read from what the server sent (never trusted to be whole). */
export function readAddonResult(value: unknown): AddonImportResult {
	const r = isRecord(value) ? value : {};
	return {
		added: count(r.added),
		updated: count(r.updated),
		unchanged: count(r.unchanged),
		skipped: skippedOf(r.skipped),
		simplified: simplifiedOf(r.simplified),
		more: count(r.more)
	};
}

function readFiles(value: unknown): ImportFilesReport {
	const r = isRecord(value) ? value : {};
	const state = r.state === 'done' || r.state === 'partial' ? r.state : 'not_done';
	return {
		state,
		reason: text(r.reason),
		added: count(r.added),
		updated: count(r.updated),
		replaced: count(r.replaced),
		unchanged: count(r.unchanged),
		folders: count(r.folders),
		trashed: count(r.trashed),
		skipped: skippedOf(r.skipped),
		more: count(r.more)
	};
}

const ADDON_STATES = ['imported', 'not_in_archive', 'not_added', 'error', 'not_done'] as const;

function readAddon(value: unknown): ImportAddonReport {
	const r = isRecord(value) ? value : {};
	const state = ADDON_STATES.find((s) => s === r.state) ?? 'not_done';
	const e = isRecord(r.error) ? r.error : null;
	return {
		id: text(r.id),
		state,
		reason: text(r.reason),
		...readAddonResult(r),
		error: e
			? {
					code: text(e.code),
					message: text(e.message),
					unit: typeof e.unit === 'string' ? e.unit : undefined,
					existing: typeof e.existing === 'number' ? e.existing : undefined,
					adding: typeof e.adding === 'number' ? e.adding : undefined,
					limit: typeof e.limit === 'number' ? e.limit : undefined
				}
			: null,
		removed: count(r.removed),
		failed: Array.isArray(r.failed)
			? r.failed.filter(isRecord).map((f) => ({ name: text(f.name), reason: text(f.reason) }))
			: []
	};
}

/**
 * The summary of an `account.import` task (`result` of GET /tasks), or null
 * when the task has none (still running, or failed before it wrote one).
 */
export function readReport(value: unknown): ImportReport | null {
	if (!isRecord(value) || !isRecord(value.files)) return null;
	return {
		mode: value.mode === 'replace' ? 'replace' : 'merge',
		cancelled: value.cancelled === true,
		interrupted: value.interrupted === true,
		unknown: value.unknown === true,
		files: readFiles(value.files),
		addons: Array.isArray(value.addons) ? value.addons.map(readAddon) : []
	};
}

/** The lost details of a list, once each, in the order they came. */
export function lostDetails(simplified: readonly ImportSimplified[]): string[] {
	return [...new Set(simplified.flatMap((s) => s.lost))];
}

/** The archive import task shown in the section: the newest `account.import`. */
export function latestImportTask<T extends { id: number; kind: string }>(
	tasks: readonly T[]
): T | null {
	let found: T | null = null;
	for (const task of tasks) {
		if (task.kind === 'account.import' && (found === null || task.id > found.id)) found = task;
	}
	return found;
}
