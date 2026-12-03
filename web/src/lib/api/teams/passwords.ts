import type { AdminPasswordRules, ChangePasswordRequest, PasswordRules } from '../types.ts';
import type { TeamsRequest } from './request.ts';

/*
 * api.teams.passwords (#275): the password rules and one's own password change.
 * The routes, their errors and the order of their checks are in types.ts,
 * "Teams: password rules and one's own password". This file belongs to #275 alone: it adds its methods to
 * `PasswordsApi`, their HTTP calls to `httpPasswords`, and their mock to
 * mock-teams/passwords.ts. Nothing else of the API needs to change.
 */

export interface PasswordsApi {
	/** GET /auth/password-rules: no session needed. */
	rules(): Promise<PasswordRules>;
	/** GET /admin/password-rules. */
	adminRules(): Promise<AdminPasswordRules>;
	/** PATCH /admin/password-rules: the fields sent change, a rule is sent whole. */
	saveRules(
		patch: Partial<PasswordRules> & { followDirectory?: boolean }
	): Promise<AdminPasswordRules>;
	/** POST /account/password: 204. */
	changeOwnPassword(request: ChangePasswordRequest): Promise<void>;
}

export function httpPasswords(request: TeamsRequest): PasswordsApi {
	return {
		rules: () => request<PasswordRules>('GET', '/auth/password-rules'),
		adminRules: () => request<AdminPasswordRules>('GET', '/admin/password-rules'),
		saveRules: (patch) => request<AdminPasswordRules>('PATCH', '/admin/password-rules', patch),
		changeOwnPassword: (body) => request<void>('POST', '/account/password', body)
	};
}
