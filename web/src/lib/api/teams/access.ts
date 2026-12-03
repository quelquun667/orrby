import type {
	EffectiveAccess,
	NodeAccess,
	PrincipalsResponse,
	UpdateNodeAccessRequest,
	UserAccessResponse
} from '../types.ts';
import type { TeamsRequest } from './request.ts';

/*
 * api.teams.access (#273): per-folder permissions, effective access and GET /principals.
 * The routes, their errors and the order of their checks are in types.ts,
 * "Teams: per-folder permissions and effective access". This file belongs to #273 alone: it adds its methods to
 * `AccessApi`, their HTTP calls to `httpAccess`, and their mock to
 * mock-teams/access.ts. Nothing else of the API needs to change.
 */

export interface AccessApi {
	/** GET /nodes/{id}/access */
	nodeAccess(nodeId: string): Promise<NodeAccess>;
	/** PUT /nodes/{id}/access: the whole new state (Save). */
	updateNodeAccess(nodeId: string, body: UpdateNodeAccessRequest): Promise<NodeAccess>;
	/** GET /nodes/{id}/access/explain?user= */
	explainAccess(nodeId: string, userId: number): Promise<EffectiveAccess>;
	/** GET /principals?q= */
	principals(q: string): Promise<PrincipalsResponse>;
	/** GET /admin/users/{id}/access?space= */
	userAccess(userId: number, spaceId: number): Promise<UserAccessResponse>;
}

export function httpAccess(request: TeamsRequest): AccessApi {
	const node = (id: string) => `/nodes/${encodeURIComponent(id)}/access`;
	return {
		nodeAccess: (id) => request('GET', node(id)),
		updateNodeAccess: (id, body) => request('PUT', node(id), body),
		explainAccess: (id, userId) => request('GET', `${node(id)}/explain?user=${userId}`),
		principals: (q) => request('GET', `/principals?q=${encodeURIComponent(q)}`),
		userAccess: (userId, spaceId) =>
			request('GET', `/admin/users/${userId}/access?space=${spaceId}`)
	};
}
