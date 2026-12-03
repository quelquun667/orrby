import { API_BASE } from '#lib/api/client.ts';

/*
 * The routes of the import of Windows rights (internal/addons/ntfsimport):
 * POST /preview?space= with the script's file, then POST /apply?space=
 * &fingerprint= with the same file and the same replaceRoot choice. An
 * administrator by session only. The root of the share replaces the root
 * entries of the space (the members of a team space) only with
 * replaceRoot=true; it is shown in the preview either way.
 */
export const NTFS_BASE = `${API_BASE}/addons/ntfsimport`;

export type ImportLevel = 'drop' | 'read' | 'write' | 'full';

export type WarningCode =
	| 'deny'
	| 'deny_inherited'
	| 'scope'
	| 'system_sid'
	| 'unknown_sid'
	| 'narrow_rights'
	| 'no_delete'
	| 'invalid_rule'
	| 'deny_group'
	| 'inactive_account';

/** Why the file cannot be applied: only a complete walk of the share is. */
export type RefusalCode = 'export_errors' | 'export_incomplete';

/** Why a folder found is locked instead of imported. */
export type ManualReason = 'deny_group' | 'deny_unknown' | 'deny_via_group' | 'invalid_rule';

/** Why a SID gets nothing: unknown, an account of a machine, disabled, missing. */
export type UnknownReason = 'unknown' | 'local' | 'disabled' | 'missing';

export interface ImportEntry {
	kind: 'user' | 'group';
	id: number;
	name: string;
	sid: string;
	level: ImportLevel;
}

export interface ImportWarning {
	code: WarningCode;
	sid: string;
	/** The name Windows gave: untrusted, shown as text only. */
	name: string;
	rights: string;
	detail: string;
}

export interface ImportFolder {
	path: string;
	found: boolean;
	/** The root of the share, shown but not applied (replaceRoot off). */
	kept: boolean;
	cutInheritance: boolean;
	entries: ImportEntry[];
	warnings: ImportWarning[];
}

export interface ImportPreview {
	fingerprint: string;
	root: string;
	folders: ImportFolder[];
	unknown: { sid: string; name: string; reason?: UnknownReason; folders: string[] }[];
	missing: string[];
	errors: { Path: string; Message: string }[];
	folderCount: number;
	entryCount: number;
	refusals: RefusalCode[];
	/** Folders locked (inheritance cut, no entry) to set by hand. */
	manual: { path: string; reason: ManualReason }[];
	/** Paths of the file that name one folder of the space. */
	conflicts: string[][];
	/** A Deny at the root of the share blocks applying. */
	rootManual: boolean;
	/** The box is ticked but the root of the share gives no entry. */
	rootEmpty: boolean;
	/** Applying is refused: refusals, conflicts or rootManual. */
	blocked: boolean;
}

export class ImportError extends Error {
	readonly status: number;
	readonly code: string;

	constructor(status: number, code: string, message: string) {
		super(message);
		this.name = 'ImportError';
		this.status = status;
		this.code = code;
	}
}

async function send(path: string, file: Blob, fetchFn: typeof fetch): Promise<ImportPreview> {
	const response = await fetchFn(`${NTFS_BASE}${path}`, {
		method: 'POST',
		credentials: 'same-origin',
		headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
		body: file
	});
	const body = (await response.json().catch(() => null)) as
		ImportPreview | { error?: { code?: string; message?: string } } | null;
	if (!response.ok) {
		const error = body && 'error' in body ? body.error : undefined;
		throw new ImportError(response.status, error?.code ?? 'internal', error?.message ?? '');
	}
	return body as ImportPreview;
}

const rootQuery = (replaceRoot: boolean) => (replaceRoot ? '&replaceRoot=true' : '');

export function previewImport(
	space: number,
	file: Blob,
	fetchFn: typeof fetch = fetch,
	replaceRoot = false
) {
	return send(`/preview?space=${space}${rootQuery(replaceRoot)}`, file, fetchFn);
}

export function applyImport(
	space: number,
	fingerprint: string,
	file: Blob,
	fetchFn: typeof fetch = fetch,
	replaceRoot = false
) {
	return send(
		`/apply?space=${space}&fingerprint=${encodeURIComponent(fingerprint)}${rootQuery(replaceRoot)}`,
		file,
		fetchFn
	);
}
