import type {
	CreateGroupRequest,
	CreateTeamSpaceRequest,
	DeleteTeamSpaceRequest,
	GroupDetail,
	GroupsResponse,
	TeamSpace,
	TeamSpacesResponse,
	UpdateGroupRequest,
	UpdateTeamSpaceRequest
} from '../types.ts';
import type { TeamsRequest } from './request.ts';

/*
 * api.teams.groups (#272): groups and team spaces (GET /principals is #273's, in access).
 * The routes, their errors and the order of their checks are in types.ts,
 * "Teams: groups" and "Teams: team spaces". This file belongs to #272 alone: it adds its methods to
 * `GroupsApi`, their HTTP calls to `httpGroups`, and their mock to
 * mock-teams/groups.ts. Nothing else of the API needs to change.
 */

export interface GroupsApi {
	/** GET /admin/groups */
	listGroups(): Promise<GroupsResponse>;
	/** GET /admin/groups/{id} */
	getGroup(id: number): Promise<GroupDetail>;
	/** POST /admin/groups */
	createGroup(request: CreateGroupRequest): Promise<GroupDetail>;
	/** PATCH /admin/groups/{id} */
	updateGroup(id: number, request: UpdateGroupRequest): Promise<GroupDetail>;
	/** DELETE /admin/groups/{id} */
	deleteGroup(id: number): Promise<void>;
	/** GET /admin/spaces: every team space, deleted ones included. */
	listTeamSpaces(): Promise<TeamSpacesResponse>;
	/** POST /admin/spaces */
	createTeamSpace(request: CreateTeamSpaceRequest): Promise<TeamSpace>;
	/** PATCH /admin/spaces/{id} */
	updateTeamSpace(id: number, request: UpdateTeamSpaceRequest): Promise<TeamSpace>;
	/** DELETE /admin/spaces/{id}: soft, restorable for 30 days. */
	deleteTeamSpace(id: number, request: DeleteTeamSpaceRequest): Promise<void>;
	/** POST /admin/spaces/{id}/restore */
	restoreTeamSpace(id: number): Promise<TeamSpace>;
}

export function httpGroups(request: TeamsRequest): GroupsApi {
	return {
		listGroups: () => request('GET', '/admin/groups'),
		getGroup: (id) => request('GET', `/admin/groups/${id}`),
		createGroup: (body) => request('POST', '/admin/groups', body),
		updateGroup: (id, body) => request('PATCH', `/admin/groups/${id}`, body),
		deleteGroup: (id) => request('DELETE', `/admin/groups/${id}`),
		listTeamSpaces: () => request('GET', '/admin/spaces'),
		createTeamSpace: (body) => request('POST', '/admin/spaces', body),
		updateTeamSpace: (id, body) => request('PATCH', `/admin/spaces/${id}`, body),
		deleteTeamSpace: (id, body) => request('DELETE', `/admin/spaces/${id}`, body),
		restoreTeamSpace: (id) => request('POST', `/admin/spaces/${id}/restore`)
	};
}
