import type {
	AdminApiTokensResponse,
	ApiTokensResponse,
	CreateApiTokenRequest,
	CreateApiTokenResponse
} from '../types.ts';
import type { TeamsRequest } from './request.ts';

/*
 * api.teams.tokens (#276): the personal API tokens, the caller's and everyone's.
 * The routes, their errors and the order of their checks are in types.ts,
 * "Teams: personal API tokens". This file belongs to #276 alone: it adds its methods to
 * `TokensApi`, their HTTP calls to `httpTokens`, and their mock to
 * mock-teams/tokens.ts. Nothing else of the API needs to change.
 */
export interface TokensApi {
	/** GET /account/tokens: the caller's tokens (a dead one stays 30 days). */
	list(): Promise<ApiTokensResponse>;
	/** POST /account/tokens: the new token, its secret shown this once. */
	create(req: CreateApiTokenRequest): Promise<CreateApiTokenResponse>;
	/** DELETE /account/tokens/{id}: revokes one of the caller's. */
	revoke(id: number): Promise<void>;
	/** GET /admin/tokens: everyone's, for an administrator. */
	listAll(): Promise<AdminApiTokensResponse>;
	/** DELETE /admin/tokens/{id}: revokes anyone's, for an administrator. */
	revokeAny(id: number): Promise<void>;
}

export function httpTokens(request: TeamsRequest): TokensApi {
	return {
		list: () => request<ApiTokensResponse>('GET', '/account/tokens'),
		create: (req) => request<CreateApiTokenResponse>('POST', '/account/tokens', req),
		revoke: (id) => request<void>('DELETE', `/account/tokens/${id}`),
		listAll: () => request<AdminApiTokensResponse>('GET', '/admin/tokens'),
		revokeAny: (id) => request<void>('DELETE', `/admin/tokens/${id}`)
	};
}
