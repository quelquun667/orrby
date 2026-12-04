/*
 * "My data" of My account (1.3, issues #8 and #22): the types of its calls and
 * of the summary of an import. The routes are the server's
 * (internal/api/account_export.go, account_import.go, and the `/export` and
 * `/import/*` routes of Notes, Calendar and Reminders); a test reads those
 * files to check the codes and the fields written here (go-contract.test.ts).
 */

/** What an import does with what the person already has. */
export type ImportMode = 'merge' | 'replace';

/** The components with an export and an import. */
export type DataAddonId = 'notes' | 'calendar' | 'reminders';

/** An item an import left out (`reason` is a word the screen translates). */
export interface ImportSkipped {
	name: string;
	reason: string;
}

/** An item imported without a detail Orrby does not keep (`lost`: words). */
export interface ImportSimplified {
	name: string;
	lost: string[];
}

/** The answer (200) of POST /addons/{id}/import/merge and /replace. */
export interface AddonImportResult {
	added: number;
	updated: number;
	unchanged: number;
	skipped: ImportSkipped[];
	simplified: ImportSimplified[];
	/** Entries over the 100 the two lists hold together. */
	more: number;
}

/** The files part of the summary of an archive import. */
export interface ImportFilesReport {
	state: 'done' | 'partial' | 'not_done';
	reason: string;
	added: number;
	updated: number;
	replaced: number;
	unchanged: number;
	folders: number;
	trashed: number;
	skipped: ImportSkipped[];
	more: number;
}

/** The error of a component, as the archive import copies it into the summary. */
export interface ImportAddonError {
	code: string;
	message: string;
	unit?: string;
	existing?: number;
	adding?: number;
	limit?: number;
}

/** One component's part of the summary of an archive import. */
export interface ImportAddonReport {
	id: string;
	state: 'imported' | 'not_in_archive' | 'not_added' | 'error' | 'not_done';
	reason: string;
	added: number;
	updated: number;
	unchanged: number;
	skipped: ImportSkipped[];
	simplified: ImportSimplified[];
	more: number;
	error: ImportAddonError | null;
}

/** The `result` of an `account.import` task (GET /tasks). */
export interface ImportReport {
	mode: ImportMode;
	cancelled: boolean;
	interrupted: boolean;
	unknown: boolean;
	files: ImportFilesReport;
	addons: ImportAddonReport[];
}

/** The body of POST /account/import. */
export interface ImportArchiveRequest {
	node: string;
	mode: ImportMode;
	passphrase?: string;
}

/** The archive of POST /account/export, once received. */
export interface ExportedArchive {
	blob: Blob;
	filename: string;
}

/** The calls of the section "My data" (`api.myData`). */
export interface MyDataApi {
	/** The address of the unprotected archive (GET): a link the browser downloads as it comes. */
	exportUrl(): string;
	/** POST /account/export with a passphrase: the protected archive (503 `busy`, 400 `passphrase_*`). */
	exportProtected(passphrase: string): Promise<ExportedArchive>;
	/** POST /account/import: queues the import (202); `replace` goes through the confirmation. Returns the task. */
	importArchive(request: ImportArchiveRequest): Promise<{ task: number }>;
	/**
	 * POST /addons/{id}/import/merge or /replace: the raw file as the body.
	 * `tz` is the browser's zone (Calendar and Reminders only).
	 */
	importFile(
		addon: DataAddonId,
		mode: ImportMode,
		file: Blob,
		tz?: string
	): Promise<AddonImportResult>;
	/**
	 * Whether the person already has data in the component: true or false, or
	 * null when it cannot be told cheaply (Calendar has no list without a window).
	 */
	hasData(addon: DataAddonId): Promise<boolean | null>;
}
