import { ApiError } from './client.ts';
import type {
	DirectoryApi,
	DirectoryConflict,
	DirectoryHeldSync,
	DirectorySyncReport,
	EntraGroupHit,
	EntraProblem,
	EntraStatus,
	EntraSyncReport,
	EntraSyncRun,
	EntraTestReport,
	User
} from './types.ts';

/*
 * The mock of the Entra ID component (1.11.0) for `npm run dev:mock` and the
 * tests, in memory (a reload starts from the demo). `&mockEntra=` opens each
 * state of the screens:
 *   empty      the component is added, nothing is set
 *   ready      set, a secret saved, synced ten minutes ago
 *   first      set, the first sync held as a preview
 *   running    a sync is running
 *   throttled  Graph limits the requests (429), next try at a given time
 *   soon       the client secret expires in 12 days
 *   expired    the client secret expired 3 days ago
 *   onedirectory  the AD/LDAP directory is added: adding Entra ID is refused
 * "Test" answers by the secret typed: `step1` (secret refused), `step2`
 * (permission missing), `step3` (group not found), `step4` (SSO of another
 * tenant), `public` (a public group warning); anything else works.
 */

export type EntraDemo =
	'empty' | 'ready' | 'first' | 'running' | 'throttled' | 'soon' | 'expired' | 'onedirectory';

export const ENTRA_DEMOS: readonly EntraDemo[] = [
	'empty',
	'ready',
	'first',
	'running',
	'throttled',
	'soon',
	'expired',
	'onedirectory'
];

const HOUR = 3600 * 1000;
const DAY = 24 * HOUR;
const MINUTE = 60 * 1000;

export const DEMO_TENANT = '0d6b8f3e-52a1-4c9e-9f0b-7a31c4e8d215';
export const DEMO_CLIENT = '9c1e47b2-3d5a-4f68-8b02-e6a7f3d90c14';

/** The groups of the demo tenant, by id. */
const GROUPS: (EntraGroupHit & { people: number })[] = [
	{ id: '5b1f6c2a-0e47-4d93-8a15-c2d7e9f40b61', name: 'Équipe', kind: 'security', people: 12 },
	{ id: '7e3a9d10-6b2c-4f58-91ce-3a8f05d2b7c4', name: 'Direction', kind: 'security', people: 4 },
	{
		id: '2c84f1b7-9a3e-4d06-b5e8-1f6a70c93d2e',
		name: 'Comptabilité',
		kind: 'security',
		people: 6
	},
	{
		id: 'a4d0e65c-1f87-42b9-9c3d-5e2b8f71a096',
		name: 'Tout le monde',
		kind: 'microsoft365',
		people: 41
	},
	{
		id: 'e91b3c78-d052-4a6f-8e14-0b7c5a29f3d8',
		name: 'Direction générale',
		kind: 'microsoft365',
		people: 3
	},
	{
		id: '3f6a2e94-7c18-4b05-a9d3-8e0c41b6f257',
		name: 'Administrateurs Orrby',
		kind: 'security',
		people: 2
	}
];

/** The name of a group of the demo tenant, '' for an id it does not know. */
export const demoGroupName = (id: string) => GROUPS.find((g) => g.id === id)?.name ?? '';

const SETTINGS_READY = {
	cloud: 'global',
	tenantId: DEMO_TENANT,
	clientId: DEMO_CLIENT,
	secretExpiresOn: '',
	groups: [GROUPS[0].id, GROUPS[1].id],
	adminGroup: GROUPS[5].id,
	includeGuests: false,
	intervalMinutes: 60
};

export interface MockEntraContext {
	demo: EntraDemo;
	delay(): Promise<void>;
	now(): number;
	admin(): User;
	secretSet: { get(): boolean; set(set: boolean): void };
}

/** The settings the demo opens with: set in every state but `empty`. */
export function entraDemoSettings(demo: EntraDemo): Record<string, unknown> {
	return demo === 'empty' || demo === 'onedirectory' ? {} : { ...SETTINGS_READY };
}

const emptyReport = (fields: Partial<EntraSyncReport> = {}): EntraSyncReport => ({
	held: false,
	heldFor: [],
	wouldDisable: 0,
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

const dateOf = (ms: number) => new Date(ms).toISOString().slice(0, 10);

export interface MockEntra extends Pick<
	DirectoryApi,
	| 'entraStatus'
	| 'entraSync'
	| 'testEntra'
	| 'searchEntraGroups'
	| 'setEntraSecret'
	| 'clearEntraSecret'
> {
	/** The first sync held as a preview (`first`), null otherwise. */
	held(): DirectoryHeldSync | null;
	/** The held sync was applied (the core's route): the status says it. */
	applied(report: DirectorySyncReport): void;
	/** The "To link" rows of the demo: an Entra ID row, a guest, a directory removed. */
	conflicts(users: readonly User[]): DirectoryConflict[];
}

export function mockEntra(context: MockEntraContext): MockEntra {
	const { demo } = context;
	const at = (ms: number) => new Date(context.now() - ms).toISOString();
	const set = demo !== 'empty' && demo !== 'onedirectory';
	const guestsSkipped = set ? (demo === 'first' ? 3 : 2) : 0;
	const readGroups = (ids: string[]) =>
		ids.map((id) => ({
			id,
			name: demoGroupName(id) || id,
			people: GROUPS.find((g) => g.id === id)?.people ?? 0,
			missing: false
		}));

	const report = emptyReport({ created: 0, updated: 1 });
	let status: EntraStatus = {
		secretSet: context.secretSet.get(),
		secretExpiresOn: '',
		secretExpiry: '',
		running: false,
		lastSync: demo === 'first' || !set ? null : at(10 * MINUTE),
		lastError: '',
		failures: 0,
		report: demo === 'first' || !set ? null : report,
		history:
			demo === 'first' || !set
				? []
				: [
						{ at: at(10 * MINUTE), error: '', report },
						{ at: at(70 * MINUTE), error: '', report: emptyReport() },
						{
							at: at(130 * MINUTE),
							error: '' as const,
							report: emptyReport({ created: 14, groupsCreated: 2 })
						}
					],
		groups: demo === 'first' || !set ? [] : readGroups([GROUPS[0].id, GROUPS[1].id]),
		adminGroup: demo === 'first' || !set ? null : readGroups([GROUPS[5].id])[0],
		guestsSkipped
	};
	let held: DirectoryHeldSync | null = null;
	if (demo === 'first') {
		held = {
			heldAt: at(5 * MINUTE),
			kind: 'entra',
			report: {
				held: true,
				heldFor: ['first'],
				wouldDisable: 0,
				rejected: 0,
				adminsGranted: 2,
				adminsRevoked: 0,
				membersRemoved: 0,
				created: 16,
				updated: 0,
				disabled: 0,
				reenabled: 0,
				missing: 0,
				conflicts: 3,
				groupsCreated: 2,
				groupsUpdated: 0
			}
		};
		status = {
			...status,
			lastSync: held.heldAt,
			report: emptyReport({
				held: true,
				heldFor: ['first'],
				created: 16,
				conflicts: 3,
				groupsCreated: 2
			}),
			history: [
				{
					at: held.heldAt,
					error: '',
					report: emptyReport({
						held: true,
						heldFor: ['first'],
						created: 16,
						conflicts: 3,
						groupsCreated: 2
					})
				}
			],
			groups: readGroups([GROUPS[0].id, GROUPS[1].id]),
			adminGroup: readGroups([GROUPS[5].id])[0]
		};
	}
	if (demo === 'running') status.running = true;
	if (demo === 'throttled') {
		const run: EntraSyncRun = { at: at(2 * MINUTE), error: '', report: null };
		status = {
			...status,
			lastError: 'entra_throttled',
			retryAt: new Date(context.now() + 10 * MINUTE).toISOString(),
			failures: 2,
			history: [{ ...run, error: 'entra_throttled' as never }, ...status.history]
		};
	}
	if (demo === 'soon') {
		status.secretExpiresOn = dateOf(context.now() + 12 * DAY);
		status.secretExpiry = 'soon';
	}
	if (demo === 'expired') {
		status.secretExpiresOn = dateOf(context.now() - 3 * DAY);
		status.secretExpiry = 'expired';
		status.lastError = 'entra_secret_expired';
		status.failures = 1;
	}
	// A sync started from the screen runs for three reads of the status.
	let runningReads = demo === 'running' ? Number.POSITIVE_INFINITY : 0;

	const secretOf = () => context.secretSet.get();
	const notConfigured = () =>
		new ApiError(409, 'addon_entra_not_configured', 'Set the tenant and the application first');

	return {
		async entraStatus() {
			await context.delay();
			context.admin();
			if (runningReads > 0 && runningReads !== Number.POSITIVE_INFINITY) {
				runningReads--;
				if (runningReads === 0) {
					const done = emptyReport({ updated: 1 });
					status = {
						...status,
						running: false,
						lastSync: at(0),
						lastError: '',
						failures: 0,
						retryAt: undefined,
						report: done,
						history: [
							{ at: at(0), error: '' as const, report: done },
							...status.history
						].slice(0, 8)
					};
				}
			}
			return { ...structuredClone(status), secretSet: context.secretSet.get() };
		},

		async entraSync() {
			await context.delay();
			context.admin();
			if (status.running) {
				throw new ApiError(409, 'addon_entra_sync_running', 'A sync is already running');
			}
			if (!secretOf()) throw notConfigured();
			if (status.secretExpiry === 'expired') {
				throw new ApiError(
					409,
					'addon_entra_secret_expired',
					'The client secret has expired'
				);
			}
			status = { ...status, running: true };
			runningReads = 3;
			return { running: true };
		},

		async testEntra(settings, secret) {
			await context.delay();
			context.admin();
			const body = settings as { groups?: string[]; adminGroup?: string; tenantId?: string };
			const typed = secret ?? '';
			const fail = (
				step: 1 | 2 | 3 | 4,
				key: EntraProblem,
				extra: Partial<EntraTestReport> = {}
			): EntraTestReport => ({
				ok: false,
				step,
				key,
				people: 0,
				peopleAtLeast: false,
				guestsSkipped: 0,
				groups: [],
				warnings: [],
				...extra
			});
			if (!typed && !context.secretSet.get()) {
				return fail(1, 'entra_no_secret');
			}
			if (typed === 'step1') return fail(1, 'entra_secret_wrong');
			if (typed === 'step2')
				return fail(2, 'entra_permission_missing', { permission: 'GroupMember.Read.All' });
			const ids = body.groups ?? [];
			if (typed === 'step3') {
				const id = ids[0] ?? '';
				return fail(3, 'entra_group_not_found', {
					group: { id, name: demoGroupName(id) || id }
				});
			}
			if (typed === 'step4') {
				return fail(4, 'entra_sso_other_tenant', {
					issuer: `https://login.microsoftonline.com/${body.tenantId ?? DEMO_TENANT}/v2.0`
				});
			}
			const groups = ids.map((id) => ({
				id,
				name: demoGroupName(id) || id,
				people: GROUPS.find((g) => g.id === id)?.people ?? 5
			}));
			return {
				ok: true,
				step: 0,
				key: '',
				people: groups.reduce((sum, g) => sum + g.people, 0),
				peopleAtLeast: false,
				guestsSkipped: 0,
				groups,
				warnings:
					typed === 'public'
						? [
								{
									key: 'entra_group_public' as const,
									group: {
										id: ids[0] ?? '',
										name: demoGroupName(ids[0] ?? '') || 'Groupe'
									}
								}
							]
						: []
			};
		},

		async searchEntraGroups(q) {
			await context.delay();
			context.admin();
			if (!secretOf()) throw notConfigured();
			const wanted = q.trim().toLowerCase();
			if (wanted === '' || wanted.length > 64) {
				throw new ApiError(422, 'addon_entra_search_invalid', 'The search is not valid');
			}
			return {
				groups: GROUPS.filter(
					(g) => g.id === wanted || g.name.toLowerCase().includes(wanted)
				).map(({ id, name, kind }) => ({ id, name, kind }))
			};
		},

		async setEntraSecret(secret) {
			await context.delay();
			context.admin();
			if (secret === '' || secret.length > 1024) {
				throw new ApiError(422, 'addon_entra_secret_invalid', 'The secret is not valid');
			}
			context.secretSet.set(true);
			status = { ...status, secretSet: true };
		},

		async clearEntraSecret() {
			await context.delay();
			context.admin();
			context.secretSet.set(false);
			status = { ...status, secretSet: false };
		},

		held: () => (held ? structuredClone(held) : null),

		applied(done) {
			held = null;
			status = {
				...status,
				report: emptyReport({ ...done, held: false, heldFor: [] }),
				lastSync: at(0)
			};
		},

		conflicts(users) {
			if (demo === 'empty') return [];
			const sami = users.find((u) => u.username === 'sami');
			const admin = users.find((u) => u.isAdmin);
			const row = (c: Partial<DirectoryConflict> & { id: number; wantedName: string }) =>
				({
					kind: 'user' as const,
					source: 'ldap' as const,
					directoryKind: 'entra' as const,
					foundAt: at(10 * MINUTE),
					ignored: false,
					...c
				}) as DirectoryConflict;
			return [
				sami &&
					row({
						id: 11,
						wantedName: 'sami',
						local: { id: sami.id, name: sami.username, isAdmin: false }
					}),
				admin &&
					row({
						id: 12,
						wantedName: 'visiteur.externe',
						guest: true,
						origin: 'visiteur.externe@gmail.com',
						local: { id: admin.id, name: admin.username, isAdmin: true }
					}),
				// A row of the AD/LDAP directory, which is no longer the one added.
				row({
					id: 13,
					wantedName: 'tom',
					directoryKind: 'ldap',
					local: { id: 91, name: 'tom', isAdmin: false }
				})
			].filter(Boolean) as DirectoryConflict[];
		}
	};
}
