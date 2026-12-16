import type {
	AccountSso,
	DirectoryApi,
	DirectoryConflictList,
	DirectoryDecision,
	DirectoryHeldSync,
	DirectorySyncReport,
	EntraGroupHit,
	EntraStatus,
	EntraTestReport,
	LdapStatus,
	LdapSyncReport,
	LdapTestReport,
	SsoPublicInfo,
	SsoStatus,
	SsoTestReport
} from '../types.ts';

/** How `api.directory` calls the server: the `request` of client.ts. */
export type DirectoryRequest = <T>(method: string, path: string, body?: unknown) => Promise<T>;

const conflictPath = (id: number) => `/admin/directory/conflicts/${id}`;

/**
 * The HTTP client of `api.directory` (#306). The conflict routes are the
 * core's (#303, internal/api/directory.go), the ldap ones the component's
 * (#304, internal/addons/ldap/routes.go), the sso ones too
 * (internal/addons/sso/routes.go), and GET /auth/sso is the core's.
 */
export function createHttpDirectory(request: DirectoryRequest): DirectoryApi {
	return {
		listConflicts: () => request<DirectoryConflictList>('GET', '/admin/directory/conflicts'),
		decideConflict(id: number, decision: DirectoryDecision) {
			switch (decision.kind) {
				case 'link':
					return request<void>(
						'POST',
						`${conflictPath(id)}/link`,
						decision.confirmName === undefined
							? {}
							: { confirmName: decision.confirmName }
					);
				case 'rename':
					return request<void>('POST', `${conflictPath(id)}/rename`, {
						name: decision.name
					});
				case 'ignore':
					return request<void>('POST', `${conflictPath(id)}/ignore`);
			}
		},
		testLdap: (settings, password) =>
			request<LdapTestReport>('POST', '/addons/ldap/test', {
				settings,
				...(password ? { password } : {})
			}),
		testSso: (settings, secret) =>
			request<SsoTestReport>('POST', '/addons/sso/test', {
				settings,
				...(secret ? { secret } : {})
			}),
		ssoStatus: () => request<SsoStatus>('GET', '/addons/sso/status'),
		setSsoSecret: (secret) => request<void>('PUT', '/addons/sso/secret', { secret }),
		clearSsoSecret: () => request<void>('DELETE', '/addons/sso/secret'),
		ldapStatus: () => request<LdapStatus>('GET', '/addons/ldap/status'),
		syncNow: () => request<LdapSyncReport>('POST', '/addons/ldap/sync'),
		setLdapPassword: (password) => request<void>('PUT', '/addons/ldap/password', { password }),
		clearLdapPassword: () => request<void>('DELETE', '/addons/ldap/password'),
		// The entra addon (1.11.0, internal/addons/entra/routes.go). A sync answers 202 at once.
		entraStatus: () => request<EntraStatus>('GET', '/addons/entra/status'),
		entraSync: () => request<{ running: boolean }>('POST', '/addons/entra/sync', {}),
		testEntra: (settings, secret) =>
			request<EntraTestReport>('POST', '/addons/entra/test', {
				settings,
				...(secret ? { secret } : {})
			}),
		searchEntraGroups: (q) =>
			request<{ groups: EntraGroupHit[] }>(
				'GET',
				`/addons/entra/groups?${new URLSearchParams({ q }).toString()}`
			),
		setEntraSecret: (secret) => request<void>('PUT', '/addons/entra/secret', { secret }),
		clearEntraSecret: () => request<void>('DELETE', '/addons/entra/secret'),
		// The core keeps the held sync (decisions-311.md, 7): its own admin routes.
		heldSync: async () =>
			(await request<{ held: DirectoryHeldSync | null }>('GET', '/admin/directory/sync/held'))
				.held,
		applyHeld: async (heldAt) =>
			(
				await request<{ report: DirectorySyncReport }>(
					'POST',
					'/admin/directory/sync/held/apply',
					{ heldAt }
				)
			).report,
		ssoInfo: () => request<SsoPublicInfo>('GET', '/auth/sso'),
		// The account's own link (v0.7, internal/api/sso_link.go).
		accountSso: () => request<AccountSso>('GET', '/account/sso'),
		linkSso: (password, code) =>
			request<{ url: string }>(
				'POST',
				'/account/sso/link',
				code ? { password, code } : { password }
			),
		unlinkSso: (password, code) =>
			request<void>('POST', '/account/sso/unlink', code ? { password, code } : { password })
	};
}
