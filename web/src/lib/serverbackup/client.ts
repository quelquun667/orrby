import type { ConfirmHow, MeResponse } from '#lib/api/types.ts';
import { confirmationHolds } from './rules.ts';
import type { OffsiteApi, ServerBackupApi } from './types.ts';

/** What `api.serverBackup` borrows from the API client (client.ts). */
export interface ServerBackupDeps {
	base: string;
	request<T>(
		method: string,
		path: string,
		body?: unknown,
		headers?: Record<string, string>
	): Promise<T>;
	/** Opens the confirmation window now (client.ts `confirmNow`); fails as `cancelled` when the person gave up. */
	confirmNow(how: ConfirmHow): Promise<void>;
}

/** The header that carries the setup code (the same as the setup's). */
const SETUP_CODE = 'X-Setup-Code';

/** The HTTP client of `api.serverBackup`: the routes of the server backup (types.ts). */
export function createHttpServerBackup(deps: ServerBackupDeps): ServerBackupApi & OffsiteApi {
	const withCode = (code: string) => ({ [SETUP_CODE]: code });
	const archivePath = (name: string) => `/admin/backup/archives/${encodeURIComponent(name)}`;
	return {
		state: (options) =>
			deps.request(
				'GET',
				options?.zone === undefined
					? '/admin/backup'
					: `/admin/backup?zone=${encodeURIComponent(options.zone)}`
			),
		saveSchedule: (request) => deps.request('PUT', '/admin/backup/schedule', request),
		run: () => deps.request('POST', '/admin/backup/run'),
		confirmDownload: () => confirmFirst(deps),
		confirmArchive: () => confirmFirst(deps),
		downloadUrl: () => `${deps.base}/admin/backup`,
		archiveUrl: (name) => `${deps.base}${archivePath(name)}`,
		restoreState: (code) => deps.request('GET', '/setup/restore', undefined, withCode(code)),
		restoreManifest: (code, request) =>
			deps.request('POST', '/setup/restore/manifest', request, withCode(code)),
		restoreStart: (code, request) =>
			deps.request('POST', '/setup/restore', request, withCode(code)),
		restoreUploadEndpoint: () => `${deps.base}/setup/restore/upload/`,
		// 1.5 (#54): the copy to a bucket, and the restore from one.
		saveOffsite: (request) => deps.request('PUT', '/admin/backup/offsite', request),
		runOffsite: () => deps.request('POST', '/admin/backup/offsite/run'),
		restoreS3List: (code, request) =>
			deps.request('POST', '/setup/restore/s3/list', request, withCode(code)),
		restoreS3Download: (code, request) =>
			deps.request('POST', '/setup/restore/s3/download', request, withCode(code))
	};
}

/**
 * The recent confirmation, before a request whose answer the page cannot read
 * (the form posted into a frame, the archive the browser downloads): the
 * session's own state (GET /auth/me, `confirm.until`) says whether it still
 * holds; when it does not, the confirmation window opens now. Nothing is sent
 * to the backup routes first, so no archive is started or read for nothing.
 */
async function confirmFirst(deps: ServerBackupDeps): Promise<void> {
	const me = await deps.request<MeResponse>('GET', '/auth/me');
	if (confirmationHolds(me.confirm.until, Date.now())) return;
	await deps.confirmNow(me.confirm);
}
