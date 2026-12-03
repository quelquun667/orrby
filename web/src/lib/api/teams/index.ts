import { httpAccess, type AccessApi } from './access.ts';
import { httpAudit, type AuditApi } from './audit.ts';
import { httpGroups, type GroupsApi } from './groups.ts';
import { httpOverview, type OverviewApi } from './overview.ts';
import { httpPasswords, type PasswordsApi } from './passwords.ts';
import { httpQuotas, type QuotasApi } from './quotas.ts';
import type { TeamsRequest } from './request.ts';
import { httpTokens, type TokensApi } from './tokens.ts';

/*
 * `api.teams`: the client methods of v0.6 "Team", one part per issue, each
 * in its own file (types.ts, "Teams (v0.6)"). Wired here once for all by
 * #271: an issue never edits this file, nor `Api`, client.ts or mock.ts.
 */
export interface TeamsApi {
	groups: GroupsApi;
	access: AccessApi;
	quotas: QuotasApi;
	passwords: PasswordsApi;
	tokens: TokensApi;
	audit: AuditApi;
	overview: OverviewApi;
}

export const TEAMS_PARTS = [
	'groups',
	'access',
	'quotas',
	'passwords',
	'tokens',
	'audit',
	'overview'
] as const satisfies readonly (keyof TeamsApi)[];

export function createHttpTeams(request: TeamsRequest): TeamsApi {
	return {
		groups: httpGroups(request),
		access: httpAccess(request),
		quotas: httpQuotas(request),
		passwords: httpPasswords(request),
		tokens: httpTokens(request),
		audit: httpAudit(request),
		overview: httpOverview(request)
	};
}
