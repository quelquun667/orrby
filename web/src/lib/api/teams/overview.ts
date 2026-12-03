import type { AdminOverview } from '../types.ts';
import type { TeamsRequest } from './request.ts';

/*
 * api.teams.overview (#278): the overview of the server.
 * The route and its fields are in types.ts, "Teams: the overview of the
 * server". This file belongs to #278 alone: it adds its methods to
 * `OverviewApi`, their HTTP calls to `httpOverview`, and their mock to
 * mock-teams/overview.ts. Nothing else of the API needs to change.
 */

export interface OverviewApi {
	/** GET /admin/overview (administrators only, never a token; read only). */
	get(): Promise<AdminOverview>;
}

export function httpOverview(request: TeamsRequest): OverviewApi {
	return {
		get: () => request('GET', '/admin/overview')
	};
}
