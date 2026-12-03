import type { FileTypeRulesRequest, FileTypeRulesResponse, QuotaDefaults } from '../types.ts';
import type { TeamsRequest } from './request.ts';

/*
 * api.teams.quotas (#274): the server's quota defaults and the file type rules (a person's quota goes through updateUser).
 * The routes, their errors and the order of their checks are in types.ts,
 * "Teams: quotas" and "Teams: file type filtering". This file belongs to #274 alone: it adds its methods to
 * `QuotasApi`, their HTTP calls to `httpQuotas`, and their mock to
 * mock-teams/quotas.ts. Nothing else of the API needs to change.
 */

export interface QuotasApi {
	/** GET /admin/quotas. */
	defaults(): Promise<QuotaDefaults>;
	/** PATCH /admin/quotas: the fields sent change, `defaultBytes: null` removes the default. */
	saveDefaults(patch: Partial<QuotaDefaults>): Promise<QuotaDefaults>;
	/** GET /admin/file-types. */
	fileTypes(): Promise<FileTypeRulesResponse>;
	/** PUT /admin/file-types: the whole list. */
	saveFileTypes(body: FileTypeRulesRequest): Promise<FileTypeRulesResponse>;
}

export function httpQuotas(request: TeamsRequest): QuotasApi {
	return {
		defaults: () => request('GET', '/admin/quotas'),
		saveDefaults: (patch) => request('PATCH', '/admin/quotas', patch),
		fileTypes: () => request('GET', '/admin/file-types'),
		saveFileTypes: (body) => request('PUT', '/admin/file-types', body)
	};
}
