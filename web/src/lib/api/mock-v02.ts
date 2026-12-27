/*
 * The v0.2 part of the in-memory API (mock.ts), first contract wave (#113):
 * addons, search, favorites, recent files, links and archive listings, with
 * the rules written in types.ts. Pure functions over plain state, so mock.ts
 * keeps it in sessionStorage and the tests run it without a browser. The
 * demo data is fictional: Alex's notes, in French and English.
 */
import { ApiError } from './client.ts';
import { draftOf as entraDraftOf, validate as validateEntra } from '#lib/directory/entra.ts';
import * as tree from './mock-files.ts';
import { HISTORY_UNQUOTED_MAX_BYTES, HISTORY_UNQUOTED_MIN_BYTES } from './types.ts';
import type {
	AddonAccess,
	AddonAccessPreview,
	AddonAccessRequest,
	AddonAccessResponse,
	GroupSource,
	UserAddonsResponse,
	UserSharesSummary,
	AddedAddon,
	AddonChange,
	AddonId,
	AddonImpact,
	AddonMenuEntry,
	AddonSettingsResponse,
	AddonSearchGroup,
	AddonState,
	AdminAddon,
	AdminAddonsResponse,
	ArchiveEntry,
	ArchiveListing,
	ApplyAddonsRequest,
	FavoritesResponse,
	FieldErrors,
	FileNode,
	NodeLinksResponse,
	PlacedNode,
	RecentResponse,
	SearchResponse,
	Space
} from './types.ts';

const MIB = 1024 * 1024;
const DAY_MS = 24 * 60 * 60 * 1000;

/** An addon compiled into the binary, as the mock knows it. */
interface CatalogAddon {
	id: AddonId;
	version: string;
	idleCost: { memoryBytes: number; tasks: number };
	needsTools: boolean;
	menu: AddonMenuEntry[];
	/** It links its objects to files and folders, and answers searches. */
	links: boolean;
}

/** The addons of v0.2, sorted by id. */
export const ADDON_CATALOG: readonly CatalogAddon[] = [
	{
		id: 'caldav',
		version: '0.1.0',
		idleCost: { memoryBytes: 0, tasks: 0 },
		needsTools: false,
		menu: [],
		links: false
	},
	{
		id: 'notes',
		version: '0.2.0',
		idleCost: { memoryBytes: 2 * MIB, tasks: 0 },
		needsTools: false,
		menu: [
			{ id: 'notes', labelKey: 'addon_notes_menu', path: '/a/notes', icon: 'notebook-pen' }
		],
		links: true
	},
	{
		id: 'history',
		version: '0.3.0',
		idleCost: { memoryBytes: 2 * MIB, tasks: 1 },
		needsTools: false,
		menu: [],
		links: false
	},
	{
		id: 'videopreviews',
		version: '0.2.0',
		idleCost: { memoryBytes: 1 * MIB, tasks: 1 },
		needsTools: true,
		menu: [],
		links: false
	},
	{
		id: 'devices',
		version: '0.1.0',
		idleCost: { memoryBytes: 2 * MIB, tasks: 1 },
		needsTools: false,
		menu: [],
		links: false
	},
	{
		id: 'ntfsimport',
		version: '0.7.0',
		idleCost: { memoryBytes: 1 * MIB, tasks: 1 },
		needsTools: false,
		menu: [],
		links: false
	}
];

/** One addon's row (the `addons` table); absent: never added. */
export interface MockAddon {
	id: AddonId;
	state: AddonState;
	lastError: string | null;
	addedAt: string;
}

export interface MockFavorite {
	userId: number;
	nodeId: string;
	at: string;
}

export interface V02State {
	addons: MockAddon[];
	favorites: MockFavorite[];
	/** The Tools service answers (`docker compose --profile outils up -d`); off in the demo. */
	toolsAvailable: boolean;
	/** The settings saved by `PUT /admin/addons/{id}/settings`, by addon id. */
	settings?: Record<string, Record<string, unknown>>;
	/**
	 * Dev only (`&addons=error`, `busy`, `fail`, `devices` or `ntfsimport`): `devices` and
	 * `ntfsimport` add that component to the demo; `error` leaves an added
	 * component that needs Tools in the `error` state; `busy` refuses the next
	 * apply with 409 `addon_busy`, once; `fail` stops the next apply with a 500
	 * at the first component that needs Tools, after the changes before it, once.
	 */
	demo?:
		| 'error'
		| 'busy'
		| 'fail'
		| 'devices'
		| 'directory'
		| 'ntfsimport'
		| 'checking'
		| 'unneeded'
		| 'entra'
		| 'all';
	/** The ldap service account's password is saved (PUT /addons/ldap/password); the settings never carry it. */
	ldapPasswordSet?: boolean;
	/** The sso client secret is saved (PUT /addons/sso/secret); the settings never carry it. */
	ssoSecretSet?: boolean;
	/** 1.11.0: the entra client secret is saved (PUT /addons/entra/secret); the settings never carry it. */
	entraSecretSet?: boolean;
	/** When the signed-in account linked its SSO identity (My account), null when not. */
	ssoLinkedAt?: string | null;
	/** 1.7.0: who can use a component, by id; absent: everyone. An entry with no id: nobody. */
	access?: Record<AddonId, { users: number[]; groups: number[] }>;
}

/** The demo: Notes added two days ago, video previews available. */
export function emptyV02(
	nowMs: number,
	demo?:
		| 'error'
		| 'busy'
		| 'fail'
		| 'devices'
		| 'directory'
		| 'ntfsimport'
		| 'checking'
		| 'unneeded'
		| 'entra'
		| 'all'
): V02State {
	return {
		addons: [
			{
				id: 'notes',
				state: 'added',
				lastError: null,
				addedAt: new Date(nowMs - 2 * DAY_MS).toISOString()
			},
			{
				id: 'history',
				state: 'added',
				lastError: null,
				addedAt: new Date(nowMs - 8 * DAY_MS).toISOString()
			},
			// `&addons=devices` (dev only): the Devices component is added, so the block shows on the Home page.
			...(demo === 'devices'
				? [
						{
							id: 'devices' as const,
							state: 'added' as const,
							lastError: null,
							addedAt: new Date(nowMs - 1 * DAY_MS).toISOString()
						}
					]
				: []),
			// `&addons=ntfsimport` (dev only): the Windows rights import is added.
			...(demo === 'ntfsimport'
				? [
						{
							id: 'ntfsimport' as const,
							state: 'added' as const,
							lastError: null,
							addedAt: new Date(nowMs - 1 * DAY_MS).toISOString()
						}
					]
				: []),
			// `&addons=checking` (dev only): video previews wait for the Tools service, which is being checked.
			...(demo === 'checking'
				? [
						{
							id: 'videopreviews' as const,
							state: 'waiting_tools' as const,
							lastError: null,
							addedAt: new Date(nowMs - 1 * DAY_MS).toISOString()
						}
					]
				: []),
			// `&addons=unneeded` (dev only): video previews were removed and the Tools container still answers.
			...(demo === 'unneeded'
				? [
						{
							id: 'videopreviews' as const,
							state: 'removed' as const,
							lastError: null,
							addedAt: new Date(nowMs - 3 * DAY_MS).toISOString()
						}
					]
				: []),
			// `&addons=directory` (dev only): the directory and single sign-on components are added.
			...(demo === 'directory'
				? DIRECTORY_CATALOG.filter((addon) => addon.id !== 'entra').map((addon) => ({
						id: addon.id,
						state: 'added' as const,
						lastError: null,
						addedAt: new Date(nowMs - 3 * DAY_MS).toISOString()
					}))
				: []),
			// `&addons=all` (dev only): the 13 components; the calendar alone serves CalDAV, Entra ID needs the single sign-on.
			...(demo === 'all'
				? (['calendar', 'caldav', 'sso', 'entra'] as const).map((id) => ({
						id,
						state: 'added' as const,
						lastError: null,
						addedAt: new Date(nowMs - 3 * DAY_MS).toISOString()
					}))
				: []),
			// `&addons=all&mockUtcSeries` (dev only, #135): Reminders too, for the series a device wrote on UTC's clock.
			...(demo === 'all' &&
			typeof location !== 'undefined' &&
			new URLSearchParams(location.search).has('mockUtcSeries')
				? [
						{
							id: 'reminders' as const,
							state: 'added' as const,
							lastError: null,
							addedAt: new Date(nowMs - 3 * DAY_MS).toISOString()
						}
					]
				: []),
			// `&mockEntra=` (dev only): single sign-on and Entra ID are added, the AD/LDAP directory is not.
			...(demo === 'entra'
				? DIRECTORY_CATALOG.filter((addon) => addon.id !== 'ldap').map((addon) => ({
						id: addon.id,
						state: 'added' as const,
						lastError: null,
						addedAt: new Date(nowMs - 3 * DAY_MS).toISOString()
					}))
				: [])
		],
		favorites: [],
		toolsAvailable: demo === 'unneeded',
		...(demo === 'directory'
			? {
					settings: {
						ldap: {
							kind: 'ad',
							servers: ['ldaps://dc1.orrby.test', 'ldaps://dc2.orrby.test'],
							caCert: '',
							bindDn: 'CN=orrby-read,OU=Services,DC=orrby,DC=test',
							userBase: 'OU=People,DC=orrby,DC=test',
							userFilter: '',
							usernameAttr: 'sAMAccountName',
							displayNameAttr: 'displayName',
							emailAttr: 'mail',
							idAttr: 'objectGUID',
							disabledAttr: '',
							groups: ['CN=Orrby,OU=Groups,DC=orrby,DC=test'],
							adminGroup: '',
							intervalMinutes: 60
						},
						sso: {
							issuer: 'https://login.orrby.test/tenant',
							clientId: 'orrby',
							scopes: ['openid', 'profile', 'email'],
							caCert: '',
							usernameClaim: 'preferred_username',
							groupsClaim: 'groups',
							accessGroup: 'Orrby',
							allowedDomains: [],
							buttonLabel: 'Entra ID',
							linkedNoPassword: false
						}
					},
					ldapPasswordSet: true,
					ssoSecretSet: true
				}
			: {}),
		...(demo ? { demo } : {})
	};
}

interface DemoNote {
	id: string;
	title: string;
	notebook: string;
	/** The name of a node of the owner's personal space. */
	linkedTo?: string;
}

/**
 * Alex's notes. A note is private to its author: only the owner of the demo
 * (`Caller.notesOwnerId`) sees them, in the search, in the links and on the
 * badges, and a link only reaches a node of the owner's personal space.
 */
const DEMO_NOTES: readonly DemoNote[] = [
	{
		id: '1',
		title: 'Points à revoir avant envoi',
		notebook: 'Travail',
		linkedTo: 'rapport-annuel-2026.pdf'
	},
	{ id: '2', title: 'Meeting notes – Q3 roadmap', notebook: 'Work', linkedTo: 'Projets' },
	{ id: '3', title: 'Liste de courses', notebook: 'Perso' },
	{ id: '4', title: 'Idées pour Lisbonne', notebook: 'Voyages', linkedTo: 'Photos Lisbonne' },
	{ id: '5', title: 'Invoice checklist', notebook: 'Admin', linkedTo: 'Factures' },
	{ id: '6', title: 'Recette du gâteau d’Alex', notebook: 'Perso' }
];

/** Who asks, and what they can reach. */
export interface Caller {
	userId: number;
	isAdmin: boolean;
	/** The spaces they can open (GET /spaces). */
	spaces: Space[];
	files: tree.FilesState;
	v02: V02State;
	now: number;
	/** The account the demo notes belong to (the first admin). */
	notesOwnerId: number;
}

const badRequest = (message: string) => new ApiError(400, 'bad_request', message);
const notFound = () => new ApiError(404, 'not_found', 'No such file or folder');
const addonNotFound = () => new ApiError(404, 'addon_not_found', 'No such addon');

/** Lower case, without accents: "École" and "ecole" match. */
export function fold(text: string): string {
	return text.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase();
}

/**
 * The directory and single sign-on components (#306): listed only in the
 * demo `&addons=directory`, so the other demos and tests keep their list.
 */
export const DIRECTORY_CATALOG: readonly CatalogAddon[] = [
	{
		id: 'ldap',
		version: '0.7.0',
		idleCost: { memoryBytes: 12 * MIB, tasks: 1 },
		needsTools: false,
		menu: [],
		links: false
	},
	{
		id: 'sso',
		version: '0.7.0',
		idleCost: { memoryBytes: 8 * MIB, tasks: 0 },
		needsTools: false,
		menu: [],
		links: false
	},
	{
		id: 'entra',
		version: '0.1.0',
		idleCost: { memoryBytes: 3 * MIB, tasks: 1 },
		needsTools: false,
		menu: [],
		links: false
	}
];

/**
 * The components the other demos do not list (1.13.0): only in the demo
 * `&addons=all`, with the directory ones, so that the catalogue shows all 13
 * and the counts the other demos and tests read stay as they are. Idle costs
 * are the mock's own estimates.
 */
export const MORE_CATALOG: readonly CatalogAddon[] = [
	{
		id: 'calendar',
		version: '0.3.0',
		idleCost: { memoryBytes: 2 * MIB, tasks: 0 },
		needsTools: false,
		menu: [],
		links: true
	},
	{
		id: 'reminders',
		version: '0.3.0',
		idleCost: { memoryBytes: 2 * MIB, tasks: 1 },
		needsTools: false,
		menu: [],
		links: true
	},
	{
		id: 'webdav',
		version: '0.1.0',
		idleCost: { memoryBytes: 1 * MIB, tasks: 0 },
		needsTools: false,
		menu: [],
		links: false
	},
	{
		id: 'convert',
		version: '0.1.0',
		idleCost: { memoryBytes: MIB / 4, tasks: 0 },
		needsTools: true,
		menu: [],
		links: false
	}
];

/** Every component the mock knows, whichever demo lists it. */
const EVERY_ADDON: readonly CatalogAddon[] = [
	...ADDON_CATALOG,
	...DIRECTORY_CATALOG,
	...MORE_CATALOG
];

/** The components this demo knows: the four more only in `&addons=all`, so that elsewhere their ids stay unknown (404). */
function knownAddons(v02: V02State | undefined): readonly CatalogAddon[] {
	return v02?.demo === 'all' ? EVERY_ADDON : [...ADDON_CATALOG, ...DIRECTORY_CATALOG];
}

function catalogAddon(id: AddonId, v02: V02State): CatalogAddon {
	const addon = knownAddons(v02).find((a) => a.id === id);
	if (!addon) throw addonNotFound();
	return addon;
}

/** The addons that are added (any state but removed), in catalog order. */
function addedAddons(v02: V02State): { row: MockAddon; addon: CatalogAddon }[] {
	return EVERY_ADDON.flatMap((addon) => {
		const row = v02.addons.find((r) => r.id === addon.id);
		return row && row.state !== 'removed' ? [{ row, addon }] : [];
	});
}

/** GET /auth/me's `addons`. */
export function meAddons(v02: V02State): AddedAddon[] {
	return addedAddons(v02).map(({ row, addon }) => ({
		id: addon.id,
		state: row.state as AddedAddon['state'],
		menu: addon.menu
	}));
}

/** What a component needs to run, as its Go manifest says (Requires, RequiresAny). */
const NEEDS: Partial<Record<AddonId, { requires?: AddonId[]; requiresAny?: AddonId[] }>> = {
	caldav: { requiresAny: ['calendar', 'reminders'] },
	entra: { requires: ['sso'] }
};

/**
 * `requiredBy`, as the server decides it: for an added component, the
 * added ones whose Requires holds it, or whose RequiresAny holds it while no
 * other of that list is added.
 */
function requiredByIn(v02: V02State, catalog: readonly { id: AddonId }[], id: AddonId): AddonId[] {
	const added = (other: AddonId) =>
		v02.addons.some((row) => row.id === other && row.state !== 'removed');
	if (!added(id)) return [];
	return catalog
		.filter(({ id: other }) => {
			if (other === id || !added(other)) return false;
			const needs = NEEDS[other];
			if (needs?.requires?.includes(id)) return true;
			const any = needs?.requiresAny ?? [];
			return any.includes(id) && !any.some((o) => o !== id && added(o));
		})
		.map((a) => a.id);
}

/** GET /admin/addons. */
export function adminAddons(
	v02: V02State,
	dir: AccessDirectory = NO_DIRECTORY
): AdminAddonsResponse {
	const catalog = [
		...ADDON_CATALOG,
		...(v02.demo === 'directory' || v02.demo === 'entra' || v02.demo === 'all'
			? DIRECTORY_CATALOG
			: []),
		...(v02.demo === 'all' ? MORE_CATALOG : [])
	];
	return {
		addons: catalog.map((addon): AdminAddon => {
			const row = v02.addons.find((r) => r.id === addon.id);
			return {
				id: addon.id,
				nameKey: `addon_${addon.id}_name`,
				descriptionKey: `addon_${addon.id}_description`,
				version: addon.version,
				state: row?.state ?? null,
				lastError: row?.state === 'error' ? row.lastError : null,
				idleCost: addon.idleCost,
				needsTools: addon.needsTools,
				addedAt: row?.addedAt ?? null,
				audience: SERVER_ADDONS.includes(addon.id) ? 'server' : 'people',
				access: addonAccessOf(v02, addon.id, dir),
				requiredBy: requiredByIn(v02, catalog, addon.id)
			};
		}),
		toolsAvailable: v02.toolsAvailable,
		// The demo `checking`: the check never ends, so the page shows it and gives up polling.
		toolsChecking: v02.demo === 'checking',
		// The check of the demo `checking` is the first one: no answer yet.
		toolsAnswered: v02.demo !== 'checking',
		// As the server decides: the container answers and no added component needs it.
		toolsUnneeded:
			v02.toolsAvailable &&
			!catalog.some(
				(addon) =>
					addon.needsTools &&
					v02.addons.some((row) => row.id === addon.id && row.state !== 'removed')
			)
	};
}

/** GET /admin/addons/{id}/impact. */
export function addonImpact(caller: Caller, id: AddonId): AddonImpact {
	const addon = catalogAddon(id, caller.v02);
	if (addon.id === 'notes') {
		const links = DEMO_NOTES.filter((n) => n.linkedTo !== undefined).length;
		return {
			id,
			counts: [
				{ labelKey: 'addon_notes_impact_notes', count: DEMO_NOTES.length },
				{ labelKey: 'addons_impact_links', count: links }
			],
			warnings: []
		};
	}
	if (addon.id === 'history') {
		return {
			id,
			counts: [
				{ labelKey: 'addon_history_impact_versions', count: 14 },
				{ labelKey: 'addon_history_impact_bytes', count: 38 * MIB }
			],
			warnings: []
		};
	}
	const videos = caller.files.nodes.filter((n) => n.mime.startsWith('video/')).length;
	return {
		id,
		counts: [{ labelKey: 'addon_videopreviews_impact_posters', count: videos }],
		warnings: []
	};
}

/** The addons that have settings, as the server's `Configurable` ones. */
const CONFIGURABLE: readonly AddonId[] = ['history', 'ldap', 'sso', 'entra'];

/** The state of a configurable addon, or the refusal the server gives (404, 409, 409). */
function configurable(v02: V02State, id: AddonId): void {
	catalogAddon(id, v02);
	if (!CONFIGURABLE.includes(id)) {
		throw new ApiError(409, 'addon_not_configurable', 'This addon has no settings');
	}
	if (!addedAddons(v02).some(({ addon }) => addon.id === id)) {
		throw new ApiError(409, 'addon_not_added', 'This addon is not added');
	}
}

/** GET /admin/addons/{id}/settings. */
export function addonSettings(v02: V02State, id: AddonId): AddonSettingsResponse {
	configurable(v02, id);
	return { id, settings: { ...v02.settings?.[id] } };
}

const HISTORY_KEYS = ['retentionDays', 'unquotedMaxBytes'];

/** PUT /admin/addons/{id}/settings: the whole object, checked like the server does. */
export function saveAddonSettings(
	v02: V02State,
	id: AddonId,
	body: unknown
): AddonSettingsResponse {
	configurable(v02, id);
	if (typeof body !== 'object' || body === null || Array.isArray(body)) {
		throw badRequest('The settings are not a JSON object');
	}
	if (id === 'ldap' || id === 'sso') return saveDirectorySettings(v02, id, body);
	if (id === 'entra') return saveEntraSettings(v02, body);
	const settings = body as Record<string, unknown>;
	const fields: FieldErrors = {};
	const days = settings.retentionDays;
	if (
		days !== undefined &&
		!(Number.isInteger(days) && (days as number) >= 1 && (days as number) <= 365)
	) {
		fields.retentionDays = 'addon_history_settings_retention_range';
	}
	const cap = settings.unquotedMaxBytes;
	if (
		cap !== undefined &&
		cap !== null &&
		!(
			Number.isInteger(cap) &&
			(cap as number) >= HISTORY_UNQUOTED_MIN_BYTES &&
			(cap as number) <= HISTORY_UNQUOTED_MAX_BYTES
		)
	) {
		fields.unquotedMaxBytes = 'addon_history_settings_cap_range';
	}
	for (const key of Object.keys(settings)) {
		if (!HISTORY_KEYS.includes(key)) fields[key] = 'addon_history_settings_unknown';
	}
	if (Object.keys(fields).length > 0) {
		throw new ApiError(422, 'validation', 'Some settings are not valid', { fields });
	}
	v02.settings = { ...v02.settings, [id]: settings };
	return { id, settings: { ...settings } };
}

/**
 * PUT /admin/addons/ldap|sso/settings. ldap: no secret in the settings (its
 * password has its own routes), but other servers erase the saved password.
 * sso: no secret either (PUT /addons/sso/secret), erased when the issuer
 * changes; closed by default: a provider needs an access group or accepted
 * domains (422 addon_sso_settings_open on accessGroup).
 */
function saveDirectorySettings(
	v02: V02State,
	id: 'ldap' | 'sso',
	body: object
): AddonSettingsResponse {
	const settings = { ...(body as Record<string, unknown>) };
	const before = v02.settings?.[id] ?? {};
	const fields: FieldErrors = {};
	if (id === 'ldap') {
		const servers = settings.servers;
		if (!Array.isArray(servers) || servers.length === 0 || servers.length > 3) {
			fields.servers = 'addon_ldap_settings_servers_count';
		} else if (!servers.every((s) => typeof s === 'string' && /^ldaps?:\/\/[^\s/]+$/.test(s))) {
			fields.servers = 'addon_ldap_settings_server_invalid';
		}
		if (typeof settings.bindDn !== 'string' || settings.bindDn === '') {
			fields.bindDn = 'addon_ldap_settings_required';
		}
		if (typeof settings.userBase !== 'string' || settings.userBase === '') {
			fields.userBase = 'addon_ldap_settings_required';
		}
		if (Object.keys(fields).length > 0) {
			throw new ApiError(422, 'validation', 'Some settings are not valid', { fields });
		}
		if (JSON.stringify(settings.servers) !== JSON.stringify(before.servers)) {
			v02.ldapPasswordSet = false;
		}
		v02.settings = { ...v02.settings, [id]: settings };
		return { id, settings: { ...settings } };
	}
	const text = (key: string) =>
		typeof settings[key] === 'string' ? (settings[key] as string) : '';
	if (text('issuer') === '') fields.issuer = 'addon_sso_settings_required';
	else if (!/^https:\/\/[^\s]+$/.test(text('issuer')))
		fields.issuer = 'addon_sso_settings_issuer_https';
	if (text('clientId') === '') fields.clientId = 'addon_sso_settings_required';
	const domains = Array.isArray(settings.allowedDomains) ? settings.allowedDomains : [];
	if (text('issuer') !== '' && text('accessGroup') === '' && domains.length === 0) {
		fields.accessGroup = 'addon_sso_settings_open';
	}
	if (Object.keys(fields).length > 0) {
		throw new ApiError(422, 'validation', 'Some settings are not valid', { fields });
	}
	if (JSON.stringify(settings.issuer) !== JSON.stringify(before.issuer)) {
		v02.ssoSecretSet = false;
	}
	v02.settings = { ...v02.settings, [id]: settings };
	return { id, settings: { ...settings } };
}

/**
 * PUT /admin/addons/entra/settings: the server's rules (internal/addons/entra
 * settings.go). Another cloud, tenant or application erases the saved secret.
 */
function saveEntraSettings(v02: V02State, body: object): AddonSettingsResponse {
	const settings = { ...(body as Record<string, unknown>) };
	const before = v02.settings?.entra ?? {};
	const draft = entraDraftOf(settings);
	const fields = validateEntra(draft) as unknown as FieldErrors;
	if (Object.keys(fields).length > 0) {
		throw new ApiError(422, 'validation', 'Some settings are not valid', { fields });
	}
	const keys = ['cloud', 'tenantId', 'clientId'] as const;
	if (keys.some((k) => (settings[k] ?? '') !== (before[k] ?? ''))) v02.entraSecretSet = false;
	v02.settings = { ...v02.settings, entra: settings };
	return { id: 'entra', settings: { ...settings } };
}

/** Checks the whole request before changing anything, like the server. */
function checkChanges(changes: readonly AddonChange[], v02: V02State): void {
	if (changes.length === 0) throw badRequest('No change to apply');
	const seen = new Set<string>();
	for (const change of changes) {
		if (seen.has(change.id)) throw badRequest('An addon is listed twice');
		seen.add(change.id);
		catalogAddon(change.id, v02);
		if (
			change.action === 'add' &&
			(change.data !== undefined || change.confirmName !== undefined)
		) {
			throw badRequest('data and confirmName only go with remove');
		}
		if (change.data !== 'erase' && change.confirmName !== undefined) {
			throw badRequest('confirmName only goes with an erase');
		}
		if (change.from !== undefined && change.from !== 'added' && change.from !== 'removed') {
			throw badRequest('from is added or removed');
		}
		if (change.data === 'erase' && change.from === undefined) {
			throw badRequest('An erase says the state it was chosen from (from)');
		}
		if (
			change.addedAt !== undefined &&
			(change.data !== 'erase' || Number.isNaN(Date.parse(change.addedAt)))
		) {
			throw badRequest('addedAt only goes with an erase, as a date');
		}
	}
	for (const change of changes) {
		if (change.data === 'erase' && change.confirmName !== change.id) {
			throw new ApiError(
				422,
				'addon_confirm_mismatch',
				'Type the addon name to erase its data'
			);
		}
	}
}

/** What the changes before `stop` did, for the demo's 500. */
function doneBefore(request: ApplyAddonsRequest, stop: AddonChange): string {
	const done: string[] = [];
	for (const change of request.changes) {
		if (change === stop) break;
		const word =
			change.action === 'add' ? 'added' : change.data === 'erase' ? 'erased' : 'removed';
		done.push(`${word} ${change.id}`);
	}
	return done.length > 0 ? done.join(', ') : 'nothing';
}

/** POST /admin/addons/apply. */
export function applyAddons(
	v02: V02State,
	request: ApplyAddonsRequest,
	nowMs: number,
	dir: AccessDirectory = NO_DIRECTORY
): AdminAddonsResponse {
	checkChanges(request.changes, v02);
	if (v02.demo === 'busy') {
		delete v02.demo; // the other change is done: the next try goes through
		throw new ApiError(409, 'addon_busy', 'Another change is running, try again in a moment');
	}
	// An erase with nothing to erase, then a change chosen in another state
	// than the component's now (added or removed since): each refuses the
	// whole request before anything changes, as the server's.
	for (const change of request.changes) {
		const row = v02.addons.find((r) => r.id === change.id);
		if (change.data === 'erase' && !row) {
			throw new ApiError(
				409,
				'addon_no_data',
				'There is no data of this component to erase: it was never added, or its data is erased already. Nothing was changed.'
			);
		}
		const now = row && row.state !== 'removed' ? 'added' : 'removed';
		// An erase also compares the addedAt seen: added, filled and removed
		// again since, the state is the same but not the date.
		const again =
			change.data === 'erase' &&
			change.from !== undefined &&
			(change.addedAt ?? null) !== (row?.addedAt ?? null);
		if ((change.from !== undefined && change.from !== now) || again) {
			throw new ApiError(
				409,
				'addon_changed',
				'A component was added or removed since its change was chosen (another administrator, or the orrby command). Nothing was changed. Read the list again, then choose again.'
			);
		}
	}
	// One directory at a time (1.11.0, R1): nothing is changed when the plan would add both.
	const after = new Set(addedAddons(v02).map(({ addon }) => addon.id as string));
	for (const change of request.changes) {
		if (change.action === 'add') after.add(change.id);
		else after.delete(change.id);
	}
	if (after.has('ldap') && after.has('entra')) {
		throw new ApiError(
			409,
			'addon_one_directory',
			'One directory at a time. Nothing was changed.'
		);
	}
	for (const change of request.changes) {
		const addon = catalogAddon(change.id, v02);
		const row = v02.addons.find((r) => r.id === change.id);
		if (change.action === 'add') {
			if (row && row.state !== 'removed') continue;
			if (v02.demo === 'fail' && addon.needsTools) {
				delete v02.demo;
				// The server's own wording: the step that failed, what was done, what was not.
				throw new ApiError(
					500,
					'internal',
					`The change stopped at "add ${addon.id}", which failed (see the server log). ` +
						`Done before it: ${doneBefore(request, change)}. ` +
						'The database was copied first to /data/backups/orrby-before-addons-20261117T091500Z.db.'
				);
			}
			const failing = v02.demo === 'error' && addon.needsTools;
			const state: AddonState = failing
				? 'error'
				: addon.needsTools && !v02.toolsAvailable
					? 'waiting_tools'
					: 'added';
			const fresh = {
				id: addon.id,
				state,
				lastError: failing
					? 'The worker stopped after 3 failures: ffmpeg did not answer'
					: null,
				// Added again, it moves forward, as the server's.
				addedAt: new Date(
					Math.max(nowMs, row ? Date.parse(row.addedAt) + 1000 : 0)
				).toISOString()
			};
			if (row) Object.assign(row, fresh);
			else v02.addons.push(fresh);
		} else if (change.data === 'erase') {
			v02.addons = v02.addons.filter((r) => r.id !== change.id);
		} else if (row && row.state !== 'removed') {
			row.state = 'removed';
			row.lastError = null;
		}
	}
	// The names and the count of each rule, as GET /admin/addons gives them.
	return adminAddons(v02, dir);
}

/** A space the caller can open and whose folder answers (not a mount that is offline). */
export function openSpace(caller: Caller, spaceId: number): Space | undefined {
	const space = caller.spaces.find((s) => s.id === spaceId);
	return space && space.scan?.state !== 'offline' ? space : undefined;
}

/** A live node the caller may read in one of their spaces, or 404. */
function readableNode(caller: Caller, id: string): tree.MockNode {
	const node = caller.files.nodes.find((n) => n.id === id);
	if (!node || node.trashedAt || !openSpace(caller, node.spaceId)) throw notFound();
	return node;
}

/**
 * A node as listed, with `favorite` and `linkedByMe` for the caller. The mock
 * sets them only when true (absent means false, types.ts), so the listings
 * of v0.1 keep their exact shape.
 */
export function decorate(caller: Caller, node: FileNode): FileNode {
	const favorite = caller.v02.favorites.some(
		(f) => f.userId === caller.userId && f.nodeId === node.id
	);
	const linkedByMe = myNotes(caller).some((n) => linkedToNode(caller, n, node));
	return {
		...node,
		...(favorite ? { favorite } : {}),
		...(linkedByMe ? { linkedByMe } : {})
	};
}

function notesAdded(v02: V02State): boolean {
	return v02.addons.some((r) => r.id === 'notes' && r.state === 'added');
}

/** The notes the caller may see: their own, while Notes runs. */
function myNotes(caller: Caller): readonly DemoNote[] {
	return notesAdded(caller.v02) && caller.userId === caller.notesOwnerId ? DEMO_NOTES : [];
}

/** The note is linked to this node, which is in the owner's personal space. */
function linkedToNode(
	caller: Caller,
	note: DemoNote,
	node: { name: string; spaceId: number }
): boolean {
	const space = caller.spaces.find((s) => s.id === node.spaceId);
	// The owner reaches no personal space but their own.
	return note.linkedTo === node.name && space?.kind === 'personal';
}

export function placed(caller: Caller, node: tree.MockNode): PlacedNode {
	const space = caller.spaces.find((s) => s.id === node.spaceId)!;
	return {
		...decorate(caller, tree.toFileNode(caller.files, node)),
		spaceName: space.name,
		spaceKind: space.kind,
		path: tree.pathOf(caller.files, node)
	};
}

/**
 * The nodes the caller could reach by browsing: live, in their spaces, no
 * dot name in a mounted space and nothing below a dot folder (a hidden
 * folder hides its whole subtree), nothing in a mount that is offline.
 */
export function reachable(caller: Caller): tree.MockNode[] {
	const byId = new Map(caller.files.nodes.map((n) => [n.id, n]));
	const hidden = new Map<string, boolean>();
	// Hidden: the name or any ancestor's name starts with a dot.
	const isHidden = (n: tree.MockNode): boolean => {
		const known = hidden.get(n.id);
		if (known !== undefined) return known;
		const parent = n.parentId === null ? undefined : byId.get(n.parentId);
		const value = n.name.startsWith('.') || (parent !== undefined && isHidden(parent));
		hidden.set(n.id, value);
		return value;
	};
	return caller.files.nodes.filter((n) => {
		const space = openSpace(caller, n.spaceId);
		return !n.trashedAt && space && !(space.kind === 'mounted' && isHidden(n));
	});
}

/** An offset cursor ("o:40"); anything else is a 400. */
function offsetOf(cursor: string | undefined): number {
	if (cursor === undefined) return 0;
	const match = /^o:(\d{1,9})$/.exec(cursor);
	if (!match) throw badRequest('Invalid cursor');
	return Number(match[1]);
}

function limitOf(limit: number | undefined, fallback: number, max: number): number {
	if (limit === undefined) return fallback;
	if (!Number.isInteger(limit) || limit < 1 || limit > max) throw badRequest('Invalid limit');
	return limit;
}

/** GET /search. */
export function search(
	caller: Caller,
	q: string,
	options: { cursor?: string; limit?: number } = {}
): SearchResponse {
	const needle = fold(q.trim());
	if ([...needle].length < 2) {
		throw new ApiError(400, 'search_query_too_short', 'Type at least 2 characters');
	}
	const limit = limitOf(options.limit, 20, 50);
	const offset = offsetOf(options.cursor);
	const rank = (name: string) => {
		const folded = fold(name);
		if (folded === needle) return 0;
		if (folded.startsWith(needle)) return 1;
		return folded.includes(needle) ? 2 : -1;
	};
	const hits = reachable(caller)
		.map((node) => ({ node, rank: rank(node.name) }))
		.filter((h) => h.rank >= 0)
		.toSorted((a, b) => a.rank - b.rank || a.node.name.localeCompare(b.node.name));
	const page = hits.slice(offset, offset + limit).map((h) => placed(caller, h.node));
	const addons: AddonSearchGroup[] = [];
	const unavailable: AddonId[] = [];
	if (offset === 0) {
		for (const { row, addon } of addedAddons(caller.v02)) {
			if (!addon.links) continue;
			if (row.state !== 'added') {
				unavailable.push(addon.id);
				continue;
			}
			const items = myNotes(caller)
				.filter((n) => fold(n.title).includes(needle))
				.slice(0, 5)
				.map((n) => ({
					id: n.id,
					title: n.title,
					detail: n.notebook,
					path: `/a/notes/${n.id}`
				}));
			addons.push({ addon: addon.id, items });
		}
	}
	return {
		folders: page.filter((n) => n.isDir),
		files: page.filter((n) => !n.isDir),
		addons,
		unavailable,
		nextCursor: offset + limit < hits.length ? `o:${offset + limit}` : null
	};
}

/** GET /favorites. */
export function listFavorites(caller: Caller): FavoritesResponse {
	const live = new Map(reachable(caller).map((n) => [n.id, n]));
	return {
		favorites: caller.v02.favorites
			.filter((f) => f.userId === caller.userId && live.has(f.nodeId))
			.toSorted((a, b) => b.at.localeCompare(a.at))
			.map((f) => ({ ...placed(caller, live.get(f.nodeId)!), favoritedAt: f.at }))
	};
}

/** PUT /favorites/{nodeId}. */
export function addFavorite(caller: Caller, nodeId: string): void {
	readableNode(caller, nodeId);
	const mine = (f: MockFavorite) => f.userId === caller.userId && f.nodeId === nodeId;
	if (caller.v02.favorites.some(mine)) return;
	caller.v02.favorites.push({
		userId: caller.userId,
		nodeId,
		at: new Date(caller.now).toISOString()
	});
}

/** DELETE /favorites/{nodeId}. */
export function removeFavorite(caller: Caller, nodeId: string): void {
	readableNode(caller, nodeId);
	caller.v02.favorites = caller.v02.favorites.filter(
		(f) => !(f.userId === caller.userId && f.nodeId === nodeId)
	);
}

/** GET /recent. */
export function listRecent(
	caller: Caller,
	options: { cursor?: string; limit?: number } = {}
): RecentResponse {
	const limit = limitOf(options.limit, 50, 100);
	const offset = offsetOf(options.cursor);
	const files = reachable(caller)
		.filter((n) => !n.isDir)
		.toSorted((a, b) => b.modifiedAt.localeCompare(a.modifiedAt));
	return {
		items: files.slice(offset, offset + limit).map((n) => placed(caller, n)),
		nextCursor: offset + limit < files.length ? `o:${offset + limit}` : null
	};
}

/** GET /nodes/{id}/links. */
export function nodeLinks(caller: Caller, id: string): NodeLinksResponse {
	const node = readableNode(caller, id);
	const response: NodeLinksResponse = { groups: [], unavailable: [] };
	for (const { row, addon } of addedAddons(caller.v02)) {
		if (!addon.links) continue;
		if (row.state !== 'added') {
			response.unavailable.push(addon.id);
			continue;
		}
		response.groups.push({
			addon: addon.id,
			items: myNotes(caller)
				.filter((n) => linkedToNode(caller, n, node))
				.map((n) => ({
					id: n.id,
					title: n.title,
					path: `/a/notes/${n.id}`
				}))
		});
	}
	return response;
}

/** Control and bidirectional characters written as "\uXXXX", as the server sends names. */
export function escapeEntryName(name: string): string {
	return name.replace(
		// eslint-disable-next-line no-control-regex -- control characters are what it escapes
		/[\u0000-\u001f\u007f-\u009f\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/gu,
		(c) => `\\u${c.charCodeAt(0).toString(16).padStart(4, '0')}`
	);
}

/** The format of an archive from its name, or null. */
function archiveFormat(name: string): ArchiveListing['format'] | null {
	const lower = name.toLowerCase();
	if (lower.endsWith('.zip')) return 'zip';
	if (lower.endsWith('.tar')) return 'tar';
	if (lower.endsWith('.tar.gz') || lower.endsWith('.tgz')) return 'tar.gz';
	return null;
}

/** GET /nodes/{id}/archive: a made-up listing that looks like the archive's name. */
export function listArchive(caller: Caller, id: string): ArchiveListing {
	const node = readableNode(caller, id);
	const format = node.isDir ? null : archiveFormat(node.name);
	if (!format) throw new ApiError(415, 'archive_unsupported', 'Not an archive Orrby can list');
	if (/^(trop-gros|too-large)\./i.test(node.name)) {
		// Dev only: upload an archive with this name to see the 413 screen.
		throw new ApiError(413, 'archive_too_large', 'The archive index is too large to list');
	}
	const at = (days: number) => new Date(caller.now - days * DAY_MS).toISOString();
	const raw: [string, number, number, boolean?][] = [
		['Photos 2025/', 0, 300],
		['Photos 2025/Janvier/', 0, 300],
		['Photos 2025/Janvier/IMG_0001.jpg', 4.2 * MIB, 310],
		['Photos 2025/Janvier/IMG_0002.jpg', 3.9 * MIB, 310],
		['Photos 2025/Summer trip/', 0, 140],
		['Photos 2025/Summer trip/beach-sunset.jpg', 5.1 * MIB, 150],
		['Photos 2025/Summer trip/video-plage.mp4', 182 * MIB, 150],
		['Documents/', 0, 90],
		['Documents/attestation-assurance.pdf', 220 * 1024, 95],
		['Documents/facture\u202efdp.exe', 48 * 1024, 95],
		['Privé/', 0, 60],
		['Privé/relevés-bancaires.pdf', 1.1 * MIB, 61, true],
		['README.txt', 2 * 1024, 300]
	];
	const entries: ArchiveEntry[] = raw.map(([name, size, days, encrypted]) => ({
		name: escapeEntryName(name.replace(/\/$/, '')),
		size: Math.round(size),
		isDir: name.endsWith('/'),
		modifiedAt: at(days),
		encrypted: encrypted === true
	}));
	return { format, entries, truncated: false, encrypted: entries.some((e) => e.encrypted) };
}

// ---- 1.7.0: who can use each component (#78) ----

/** The components that serve the server: no "Who can use it". */
export const SERVER_ADDONS: readonly AddonId[] = ['ldap', 'sso', 'ntfsimport', 'entra'];

/** Who a rule can name: the accounts and the groups of the mock, with their members (mock.ts gathers them). */
export interface AccessDirectory {
	users: { id: number; name: string; disabled: boolean }[];
	groups: { id: number; name: string; source: GroupSource; memberIds: number[] }[];
}

export const NO_DIRECTORY: AccessDirectory = { users: [], groups: [] };

/** 404 for an id this Orrby does not have, 400 for a component that serves the server. */
function accessTarget(id: AddonId, v02: V02State | undefined): void {
	if (!knownAddons(v02).some((addon) => addon.id === id)) {
		throw new ApiError(404, 'addon_not_found', 'No such component.');
	}
	if (SERVER_ADDONS.includes(id)) {
		throw new ApiError(
			400,
			'addon_for_server',
			'This component serves the server: it has no list of who can use it.'
		);
	}
}

function accessInvalid(field: string, code: FieldErrors[string]): ApiError {
	return new ApiError(422, 'validation', 'Some fields are invalid.', {
		fields: { [field]: code }
	});
}

/** A request read as the server reads it: duplicates dropped, lists sorted. */
function accessRule(body: AddonAccessRequest): AddonAccessRequest {
	const ids = (list: unknown): number[] => {
		if (!Array.isArray(list) || list.some((n) => !Number.isInteger(n))) {
			throw badRequest('Invalid request body');
		}
		return [...new Set(list as number[])].sort((a, b) => a - b);
	};
	if (typeof body !== 'object' || body === null || typeof body.everyone !== 'boolean') {
		throw badRequest('Invalid request body');
	}
	return { everyone: body.everyone, users: ids(body.users), groups: ids(body.groups) };
}

/** addonaccess.Allowed: everyone, an account listed, or a member of a group listed. */
function letIn(rule: AddonAccessRequest, dir: AccessDirectory, userId: number): boolean {
	return (
		rule.everyone ||
		rule.users.includes(userId) ||
		dir.groups.some((g) => rule.groups.includes(g.id) && g.memberIds.includes(userId))
	);
}

/** The enabled accounts a rule lets in, each counted once. */
function accessPeople(rule: AddonAccessRequest, dir: AccessDirectory): number {
	return dir.users.filter((u) => !u.disabled && letIn(rule, dir, u.id)).length;
}

function storedRule(v02: V02State, id: AddonId): AddonAccessRequest {
	const rule = v02.access?.[id];
	return rule
		? { everyone: false, users: rule.users, groups: rule.groups }
		: { everyone: true, users: [], groups: [] };
}

/** The `access` of an AdminAddon: null for a component that serves the server. */
export function addonAccessOf(
	v02: V02State,
	id: AddonId,
	dir: AccessDirectory = NO_DIRECTORY
): AddonAccess | null {
	if (SERVER_ADDONS.includes(id)) return null;
	const rule = storedRule(v02, id);
	return {
		everyone: rule.everyone,
		users: rule.users.map((uid) => {
			const user = dir.users.find((u) => u.id === uid);
			return { id: uid, name: user?.name ?? `#${uid}`, disabled: user?.disabled ?? false };
		}),
		groups: rule.groups.map((gid) => {
			const group = dir.groups.find((g) => g.id === gid);
			return { id: gid, name: group?.name ?? `#${gid}`, source: group?.source ?? 'local' };
		}),
		people: accessPeople(rule, dir)
	};
}

/** GET /admin/addons/{id}/access. */
export function addonAccess(v02: V02State, id: AddonId, dir: AccessDirectory): AddonAccessResponse {
	accessTarget(id, v02);
	return { id, access: addonAccessOf(v02, id, dir) as AddonAccess };
}

/** PUT /admin/addons/{id}/access, checked as the server checks it. */
export function saveAddonAccess(
	v02: V02State,
	id: AddonId,
	body: AddonAccessRequest,
	dir: AccessDirectory
): AddonAccessResponse {
	accessTarget(id, v02);
	const rule = accessRule(body);
	const entries = rule.users.length + rule.groups.length;
	if (rule.everyone && entries > 0) throw accessInvalid('everyone', 'with_entries');
	if (entries > 200) throw accessInvalid('entries', 'too_many');
	if (rule.users.some((uid) => !dir.users.some((u) => u.id === uid))) {
		throw accessInvalid('users', 'unknown');
	}
	if (rule.groups.some((gid) => !dir.groups.some((g) => g.id === gid))) {
		throw accessInvalid('groups', 'unknown');
	}
	const access = { ...v02.access };
	if (rule.everyone) delete access[id];
	else access[id] = { users: rule.users, groups: rule.groups };
	v02.access = access;
	return addonAccess(v02, id, dir);
}

/** GET /admin/addons/{id}/access/preview: nothing read or saved. */
export function previewAddonAccess(
	id: AddonId,
	body: AddonAccessRequest,
	dir: AccessDirectory,
	userId: number,
	v02?: V02State
): AddonAccessPreview {
	accessTarget(id, v02);
	const rule = accessRule(body);
	return { people: accessPeople(rule, dir), includesYou: letIn(rule, dir, userId) };
}

/**
 * GET /admin/users/{id}/shares (1.9.0): Sami shares two calendars with four
 * people (the figures of the Calendar and Reminders stand-ins); everyone else
 * shares nothing.
 */
export function userShares(userId: number, dir: AccessDirectory): UserSharesSummary {
	const user = dir.users.find((u) => u.id === userId);
	if (!user) throw new ApiError(404, 'not_found', 'No such user.');
	return user.name === 'sami' ? { objects: 2, people: 4 } : { objects: 0, people: 0 };
}

/** GET /admin/users/{id}/addons: the added components that serve people, by id. */
export function userAddons(
	v02: V02State,
	userId: number,
	dir: AccessDirectory
): UserAddonsResponse {
	if (!dir.users.some((u) => u.id === userId)) {
		throw new ApiError(404, 'not_found', 'No such user.');
	}
	return {
		addons: v02.addons
			.filter((row) => row.state !== 'removed' && !SERVER_ADDONS.includes(row.id))
			.map((row) => row.id)
			.sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
			.map((id) => ({ id, allowed: letIn(storedRule(v02, id), dir, userId) }))
	};
}
