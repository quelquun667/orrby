import { ApiError } from '#lib/api/client.ts';
import type { ServerBackupApi } from './types.ts';

/** What `api.serverBackup` borrows from the API client (client.ts). */
export interface ServerBackupDeps {
	base: string;
	request<T>(
		method: string,
		path: string,
		body?: unknown,
		headers?: Record<string, string>
	): Promise<T>;
	/** A call with any body; resolves with the response when it is ok, else throws the ApiError. Replays after a confirmation. */
	raw(
		method: string,
		path: string,
		body: BodyInit | undefined,
		headers: Record<string, string>
	): Promise<Response>;
}

/** The header that carries the setup code (the same as the setup's). */
const SETUP_CODE = 'X-Setup-Code';

/** The HTTP client of `api.serverBackup`: the routes of the server backup (types.ts). */
export function createHttpServerBackup(deps: ServerBackupDeps): ServerBackupApi {
	const withCode = (code: string) => ({ [SETUP_CODE]: code });
	const archivePath = (name: string) => `/admin/backup/archives/${encodeURIComponent(name)}`;
	return {
		state: () => deps.request('GET', '/admin/backup'),
		saveSchedule: (request) => deps.request('PUT', '/admin/backup/schedule', request),
		run: () => deps.request('POST', '/admin/backup/run'),
		async confirmDownload() {
			try {
				const response = await deps.raw('POST', '/admin/backup', 'passphrase=', {
					'Content-Type': 'application/x-www-form-urlencoded',
					Accept: 'application/json'
				});
				// Not expected (an empty passphrase is refused): never keep a stream open.
				await response.body?.cancel();
			} catch (error) {
				// Confirmed: the server went on to check the passphrase, and started nothing.
				if (error instanceof ApiError && error.code === 'passphrase_too_short') return;
				throw error;
			}
		},
		async confirmArchive(name) {
			const response = await deps.raw('GET', archivePath(name), undefined, {
				Accept: 'application/json'
			});
			// Only the answer's start is wanted: the download itself is made by the browser.
			await response.body?.cancel();
		},
		downloadUrl: () => `${deps.base}/admin/backup`,
		archiveUrl: (name) => `${deps.base}${archivePath(name)}`,
		restoreState: (code) => deps.request('GET', '/setup/restore', undefined, withCode(code)),
		restoreManifest: (code, request) =>
			deps.request('POST', '/setup/restore/manifest', request, withCode(code)),
		restoreStart: (code, request) =>
			deps.request('POST', '/setup/restore', request, withCode(code)),
		restoreUploadEndpoint: () => `${deps.base}/setup/restore/upload/`
	};
}
