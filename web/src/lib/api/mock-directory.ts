import { ApiError } from './client.ts';
import { mockEntra, type EntraDemo } from './mock-entra.ts';
import type {
	DirectoryApi,
	DirectoryConflict,
	DirectoryDecision,
	DirectoryHeldSync,
	DirectorySyncReport,
	LdapStatus,
	LdapSyncReport,
	User
} from './types.ts';

/*
 * The mock of `api.directory` (#306), for `npm run dev:mock` and the tests,
 * in memory (a reload starts from the demo). It follows the rules of the core
 * (internal/api/directory.go, types.ts "DirectoryConflict"): never a merge
 * by itself, the last local administrator cannot be linked (409
 * `rescue_admin`), another administrator only with its name typed (422
 * `confirmName`), a rename to a taken name is refused (422 `name`).
 * Without `demo`, the lists are empty and there is no provider.
 */

export interface MockDirectoryContext {
	delay(): Promise<void>;
	now(): number;
	/** `&addons=directory`: names to link, runs, a held sync, a provider. */
	demo: boolean;
	/** The ldap service account's password: saved or not (the settings never carry it). */
	ldapPasswordSet: { get(): boolean; set(set: boolean): void };
	/** The sso client secret is saved (PUT /addons/sso/secret); kept here when absent. */
	ssoSecretSet?: { get(): boolean; set(set: boolean): void };
	/**
	 * The account's link (demo only), kept with the mock's state so that it
	 * outlives the reload of the return from the provider; in memory when absent.
	 */
	ssoLinkedAt?: { get(): string | null; set(at: string | null): void };
	/** #325: the sso settings' linkedNoPassword is on (absent: off). */
	ssoPasswordOff?: () => boolean;
	/** 1.11.0, `&mockEntra=`: the Entra ID component is added (mock-entra.ts); its client secret is saved. */
	entra?: { demo: EntraDemo; secretSet: { get(): boolean; set(set: boolean): void } };
	/** The signed-in administrator; 401 without a session, 403 `forbidden` for anyone else. */
	admin(): User;
	users(): readonly User[];
	updateUser(id: number, patch: Partial<User>): void;
}

/** The demo's copy of the server's rule: an access group without the groups scope. */
function groupsScopeMissing(settings: Record<string, unknown>): boolean {
	const scopes = Array.isArray(settings.scopes) ? settings.scopes : [];
	return Boolean(settings.accessGroup) && !scopes.includes('groups');
}

const HOUR = 3600 * 1000;
const DAY = 24 * HOUR;

export function mockDirectory(context: MockDirectoryContext): DirectoryApi {
	const at = (ms: number) => new Date(context.now() - ms).toISOString();
	let conflicts: DirectoryConflict[] = [];
	let held: DirectoryHeldSync | null = null;
	let ssoSecret = context.demo;
	// The account's link (demo only): linked by a round trip that the mock
	// skips, back to /account?sso=linked.
	let linkedAt: string | null = null;
	const ssoLink = context.ssoLinkedAt ?? {
		get: () => linkedAt,
		set: (at: string | null) => (linkedAt = at)
	};
	const ssoSecretSet = context.ssoSecretSet ?? {
		get: () => ssoSecret,
		set: (set: boolean) => (ssoSecret = set)
	};
	let ldap: LdapStatus = {
		passwordSet: false,
		lastSync: null,
		lastError: '',
		failures: 0,
		report: null,
		history: []
	};
	const report = (fields: Partial<DirectorySyncReport>): DirectorySyncReport => ({
		held: false,
		heldFor: [],
		wouldDisable: 0,
		rejected: 0,
		adminsGranted: 0,
		adminsRevoked: 0,
		membersRemoved: 0,
		created: 0,
		updated: 0,
		disabled: 0,
		reenabled: 0,
		missing: 0,
		conflicts: 0,
		groupsCreated: 0,
		groupsUpdated: 0,
		...fields
	});

	if (context.demo) {
		held = {
			heldAt: at(2 * HOUR),
			report: report({
				held: true,
				heldFor: ['disable'],
				wouldDisable: 37,
				membersRemoved: 4
			})
		};
		ldap = {
			passwordSet: context.ldapPasswordSet.get(),
			lastSync: at(2 * HOUR),
			lastError: '',
			failures: 0,
			report: held.report,
			history: [
				{ at: at(2 * HOUR), error: '', report: held.report },
				{ at: at(3 * HOUR), error: '', report: report({ updated: 1 }) },
				{ at: at(4 * HOUR), error: 'addon_ldap_unreachable', report: null }
			]
		};
		const local = (name: string) => context.users().find((u) => u.username === name);
		const sami = local('sami');
		const admin = context.users().find((u) => u.isAdmin);
		conflicts = [
			sami && {
				id: 1,
				kind: 'user' as const,
				source: 'ldap' as const,
				wantedName: 'sami',
				local: { id: sami.id, name: sami.username, isAdmin: false },
				foundAt: at(3 * HOUR),
				ignored: false
			},
			admin && {
				id: 2,
				kind: 'user' as const,
				source: 'ldap' as const,
				wantedName: admin.username,
				local: { id: admin.id, name: admin.username, isAdmin: true },
				foundAt: at(3 * HOUR),
				ignored: false
			},
			{
				id: 3,
				kind: 'group' as const,
				source: 'ldap' as const,
				wantedName: 'RH',
				local: { id: 1, name: 'RH', isAdmin: false },
				foundAt: at(3 * HOUR),
				ignored: false
			},
			{
				// A reserved name is written without a local account, even when one
				// holds it (owner's decision, 2026-11-26): the page only offers "Ignore".
				id: 4,
				kind: 'user' as const,
				source: 'ldap' as const,
				wantedName: 'root',
				foundAt: at(3 * HOUR),
				ignored: false
			},
			{
				// #9: a new person got the SID of a directory account that left
				// (kept disabled): Link cannot work, the page only offers "Ignore".
				id: 5,
				kind: 'user' as const,
				source: 'ldap' as const,
				wantedName: 'tom',
				local: { id: 90, name: 'emma', isAdmin: false, source: 'ldap', directory: true },
				foundAt: at(3 * HOUR),
				ignored: false,
				sidTaken: true
			}
		].filter(Boolean) as DirectoryConflict[];
		ldap.report = { ...held.report, conflicts: conflicts.length };
	}

	const entra = context.entra
		? mockEntra({
				demo: context.entra.demo,
				delay: () => context.delay(),
				now: () => context.now(),
				admin: () => context.admin(),
				secretSet: context.entra.secretSet
			})
		: null;
	if (entra) {
		held = entra.held();
		conflicts = entra.conflicts(context.users());
		ldap = { ...ldap, report: held?.report ?? null };
	}
	const entraOnly = () => {
		if (!entra) throw new ApiError(404, 'addon_not_found', 'No such component.');
		return entra;
	};

	const stale = () =>
		new ApiError(409, 'conflict_stale', 'The account changed meanwhile, read the list again');

	return {
		async listConflicts() {
			await context.delay();
			context.admin();
			return { conflicts: conflicts.map((c) => ({ ...c })) };
		},

		async decideConflict(id: number, decision: DirectoryDecision) {
			await context.delay();
			context.admin();
			const conflict = conflicts.find((c) => c.id === id);
			if (!conflict) throw new ApiError(404, 'not_found', 'No such name to link');
			if (!conflict.local && decision.kind !== 'ignore') throw stale();
			// 1.11.0: a row of a directory that is no longer the one added is only renamed or ignored.
			if (
				decision.kind === 'link' &&
				conflict.source === 'ldap' &&
				(conflict.directoryKind ?? 'ldap') !== (entra ? 'entra' : 'ldap')
			) {
				throw new ApiError(
					409,
					'conflict_directory_removed',
					'This directory is no longer added'
				);
			}
			if (decision.kind === 'link' && conflict.guest && conflict.local?.isAdmin) {
				throw new ApiError(
					409,
					'conflict_guest_admin',
					'An administrator is not linked to a guest'
				);
			}
			if (decision.kind === 'ignore') {
				conflict.ignored = true;
			} else if (decision.kind === 'rename') {
				const name = decision.name.trim();
				const taken = context
					.users()
					.some((u) => u.username.toLowerCase() === name.toLowerCase());
				if (
					name === '' ||
					taken ||
					name.toLowerCase() === conflict.wantedName.toLowerCase()
				) {
					throw new ApiError(422, 'validation', 'Some fields are invalid', {
						fields: { name: taken || name !== '' ? 'taken' : 'required' }
					});
				}
				if (conflict.kind === 'user' && conflict.local) {
					context.updateUser(conflict.local.id, { username: name });
				}
				conflicts = conflicts.filter((c) => c.id !== id);
			} else {
				const local = conflict.local!;
				// Like the server: a directory account or group is never linked.
				if (local.directory) throw stale();
				if (conflict.kind === 'user' && local.isAdmin) {
					const others = context
						.users()
						.filter(
							(u) =>
								u.isAdmin &&
								u.source === 'local' &&
								!u.disabled &&
								u.id !== local.id
						);
					if (others.length === 0) {
						throw new ApiError(
							409,
							'rescue_admin',
							'The last local administrator stays local'
						);
					}
					if (decision.confirmName !== local.name) {
						throw new ApiError(422, 'validation', 'Some fields are invalid', {
							fields: { confirmName: 'invalid' }
						});
					}
				}
				if (conflict.kind === 'user') {
					context.updateUser(local.id, { source: conflict.source });
				}
				conflicts = conflicts.filter((c) => c.id !== id);
			}
		},

		async testLdap(settings, password) {
			await context.delay();
			context.admin();
			const text = JSON.stringify(settings);
			if (text.includes('broken')) {
				return {
					ok: false,
					step: 'tls' as const,
					key: 'addon_ldap_tls' as const,
					certificate: {
						subject: 'CN=dc1.orrby.test',
						issuer: 'CN=ORRBY-DC-CA, DC=orrby, DC=test',
						names: ['dc1.orrby.test'],
						notAfter: at(-400 * DAY)
					},
					usersFound: 0,
					lockoutThreshold: 0,
					lockoutWarning: false,
					caExpired: false
				};
			}
			if (!password && !context.ldapPasswordSet.get()) {
				return {
					ok: false,
					step: 'bind' as const,
					key: 'addon_ldap_no_password' as const,
					usersFound: 0,
					lockoutThreshold: 0,
					lockoutWarning: false,
					caExpired: false
				};
			}
			return {
				ok: true,
				step: '' as const,
				key: '' as const,
				usersFound: 120,
				lockoutThreshold: 5,
				lockoutWarning: true,
				caExpired: false
			};
		},

		async testSso(settings, secret) {
			await context.delay();
			context.admin();
			const text = JSON.stringify(settings);
			const broken = text.includes('broken') || text.includes('http://');
			// Like the server: a typed secret stands for the saved one.
			const noSecret = !secret && !ssoSecretSet.get();
			return broken || noSecret
				? {
						ok: false,
						problems: [
							broken
								? ('addon_sso_test_unreachable' as const)
								: ('addon_sso_test_no_secret' as const)
						],
						warnings: [],
						certificate: null,
						endpoints: null
					}
				: {
						ok: true,
						problems: [],
						warnings: groupsScopeMissing(settings)
							? ['addon_sso_test_warn_groups_scope' as const]
							: [],
						certificate: null,
						endpoints: {
							authorization: 'https://login.orrby.test/authorize',
							token: 'https://login.orrby.test/token',
							keys: 'https://login.orrby.test/keys'
						}
					};
		},

		async ssoStatus() {
			await context.delay();
			context.admin();
			const secretSet = ssoSecretSet.get();
			return {
				configured: context.demo,
				secretSet,
				ready: context.demo && secretSet,
				open: false,
				caExpired: false,
				lastError: null
			};
		},

		async setSsoSecret(secret: string) {
			await context.delay();
			context.admin();
			if (secret === '') {
				throw new ApiError(422, 'addon_sso_secret_invalid', 'enter the client secret');
			}
			ssoSecretSet.set(true);
		},

		async clearSsoSecret() {
			await context.delay();
			context.admin();
			ssoSecretSet.set(false);
		},

		async ldapStatus() {
			await context.delay();
			context.admin();
			return { ...structuredClone(ldap), passwordSet: context.ldapPasswordSet.get() };
		},

		async syncNow(): Promise<LdapSyncReport> {
			await context.delay();
			context.admin();
			const done = report({ updated: 2 });
			const run = { at: at(0), error: '' as const, report: done };
			ldap = {
				...ldap,
				lastSync: run.at,
				lastError: '',
				failures: 0,
				report: done,
				history: [run, ...ldap.history].slice(0, 8)
			};
			return structuredClone(done);
		},

		async setLdapPassword(password: string) {
			await context.delay();
			context.admin();
			if (password === '') {
				throw new ApiError(422, 'addon_ldap_password_invalid', 'The password is not valid');
			}
			context.ldapPasswordSet.set(true);
		},

		async clearLdapPassword() {
			await context.delay();
			context.admin();
			context.ldapPasswordSet.set(false);
		},

		// Async, so that "no Entra ID here" is a rejected call like the server's 404, never a throw out of the call itself.
		entraStatus: async () => entraOnly().entraStatus(),
		entraSync: async () => entraOnly().entraSync(),
		testEntra: async (settings, secret) => entraOnly().testEntra(settings, secret),
		searchEntraGroups: async (q) => entraOnly().searchEntraGroups(q),
		setEntraSecret: async (secret) => entraOnly().setEntraSecret(secret),
		clearEntraSecret: async () => entraOnly().clearEntraSecret(),

		async heldSync() {
			await context.delay();
			context.admin();
			return held ? structuredClone(held) : null;
		},

		async applyHeld(heldAt: string) {
			await context.delay();
			context.admin();
			if (!held) throw new ApiError(404, 'not_found', 'No sync is held');
			if (held.heldAt !== heldAt) {
				throw new ApiError(409, 'conflict_stale', 'A newer sync replaced it');
			}
			const done = report({
				...held.report,
				held: false,
				heldFor: [],
				disabled: held.report.wouldDisable
			});
			held = null;
			ldap = { ...ldap, report: done };
			entra?.applied(done);
			return structuredClone(done);
		},

		async ssoInfo() {
			await context.delay();
			// The server always answers: no button outside the demo.
			return context.demo || entra
				? { enabled: true, label: 'Entra ID' }
				: { enabled: false, label: '' };
		},

		async accountSso() {
			await context.delay();
			const ssoLinkedAt = ssoLink.get();
			const linked = ssoLinkedAt !== null;
			// The mock does not model the rescue administrator: the option
			// applies to whoever is signed in.
			const passwordOff = context.ssoPasswordOff?.() === true;
			// 1.11.0: an account of the Entra ID sync links itself, nothing to do here.
			if (entra) {
				return {
					enabled: true,
					label: 'Entra ID',
					linked: true,
					linkedAt: new Date(context.now() - 2 * DAY).toISOString(),
					identity: 'alex@contoso.example',
					canLink: false,
					canUnlink: false,
					needsCode: false,
					passwordOff: false
				};
			}
			return context.demo
				? {
						enabled: true,
						label: 'Entra ID',
						linked,
						...(ssoLinkedAt
							? { linkedAt: ssoLinkedAt, identity: 'alex@entra.example' }
							: {}),
						canLink: !linked,
						canUnlink: linked && !passwordOff,
						needsCode: false,
						passwordOff
					}
				: {
						enabled: false,
						label: '',
						linked: false,
						canLink: false,
						canUnlink: false,
						needsCode: false,
						passwordOff: false
					};
		},

		async linkSso(password) {
			await context.delay();
			if (!context.demo) throw new ApiError(404, 'sso_off', 'Single sign-on is not on.');
			if (password === '')
				throw new ApiError(403, 'wrong_password', 'This password is not right.');
			if (ssoLink.get()) throw new ApiError(409, 'already_linked', 'Already linked.');
			ssoLink.set(new Date(context.now()).toISOString());
			return { url: '/account?sso=linked' };
		},

		async unlinkSso(password) {
			await context.delay();
			if (password === '')
				throw new ApiError(403, 'wrong_password', 'This password is not right.');
			if (!ssoLink.get()) throw new ApiError(409, 'not_linked', 'Not linked.');
			if (context.ssoPasswordOff?.())
				throw new ApiError(
					403,
					'sso_required',
					'This account signs in through single sign-on.'
				);
			ssoLink.set(null);
		}
	};
}
