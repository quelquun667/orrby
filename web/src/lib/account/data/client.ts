import type { MyDataApi } from './types.ts';
import { contentTypeOf, readAddonResult } from './rules.ts';

/** What `api.myData` borrows from client.ts: its JSON call, and a call that gives back the whole response. */
export interface MyDataDeps {
	base: string;
	request<T>(method: string, path: string, body?: unknown): Promise<T>;
	/** A call with any body; resolves with the response when it is ok, else throws the ApiError. Replays after a confirmation. */
	raw(
		method: string,
		path: string,
		body: BodyInit | undefined,
		headers: Record<string, string>
	): Promise<Response>;
}

/** The name in a `Content-Disposition` (`attachment; filename="orrby-alex-2026-12-04.zip.age"`), or a fallback. */
export function filenameOf(header: string | null, fallback: string): string {
	const match = header ? /filename="([^"]+)"/.exec(header) : null;
	return match ? match[1] : fallback;
}

/** The HTTP client of `api.myData`: the routes of internal/api/account_export.go and account_import.go, and of the components. */
export function createHttpMyData(deps: MyDataDeps): MyDataApi {
	return {
		exportUrl: () => `${deps.base}/account/export`,
		async exportProtected(passphrase) {
			const response = await deps.raw(
				'POST',
				'/account/export',
				JSON.stringify({ passphrase }),
				{
					'Content-Type': 'application/json',
					Accept: 'application/octet-stream'
				}
			);
			return {
				blob: await response.blob(),
				filename: filenameOf(
					response.headers.get('Content-Disposition'),
					'orrby-export.zip.age'
				)
			};
		},
		importArchive: (request) =>
			deps.request<{ task: number }>('POST', '/account/import', request),
		async importFile(addon, mode, file, tz) {
			const query = tz && addon !== 'notes' ? `?tz=${encodeURIComponent(tz)}` : '';
			const response = await deps.raw(
				'POST',
				`/addons/${addon}/import/${mode}${query}`,
				file,
				{ 'Content-Type': contentTypeOf(addon), Accept: 'application/json' }
			);
			return readAddonResult(await response.json());
		},
		async hasData(addon) {
			try {
				if (addon === 'notes') {
					const list = await deps.request<{ notes?: unknown[] }>(
						'GET',
						'/addons/notes/notes?limit=1'
					);
					return (list.notes?.length ?? 0) > 0;
				}
				if (addon === 'reminders') {
					const list = await deps.request<{ reminders?: unknown[] }>(
						'GET',
						'/addons/reminders/reminders?limit=1'
					);
					return (list.reminders?.length ?? 0) > 0;
				}
			} catch {
				return null;
			}
			return null;
		}
	};
}
