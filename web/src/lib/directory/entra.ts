import type { EntraCloud, EntraProblem, EntraSettings } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';

/*
 * The settings form of the Entra ID component (1.11.0) as data: the draft it
 * edits, what is sent, what is checked before "Save", and the sentence of
 * each problem the component names. The checks are the server's
 * (internal/addons/entra/settings.go, contract "Réglages"): a mistake is told
 * before any call. The client secret is never part of the settings: it goes
 * by its own route (PUT /addons/entra/secret), after them.
 */

/** The json keys the form sends: exactly the server's settings (entra-contract.test.ts). */
export const ENTRA_SETTING_KEYS = [
	'cloud',
	'tenantId',
	'clientId',
	'secretExpiresOn',
	'groups',
	'adminGroup',
	'includeGuests',
	'intervalMinutes'
] as const;

export const ENTRA_CLOUDS: readonly { value: EntraCloud; label: () => string }[] = [
	{ value: 'global', label: m.addon_entra_cloud_global },
	{ value: 'usgov', label: m.addon_entra_cloud_usgov },
	{ value: 'usgovdod', label: m.addon_entra_cloud_usgovdod },
	{ value: 'china', label: m.addon_entra_cloud_china }
];

export const MAX_GROUPS = 1000;
export const MIN_INTERVAL = 15;
export const MAX_INTERVAL = 1440;
export const DEFAULT_INTERVAL = 60;

/** A group of the settings: its id, and its name when a read or a search told it ('' otherwise). */
export interface GroupRef {
	id: string;
	name: string;
}

export interface EntraDraft {
	cloud: EntraCloud;
	tenantId: string;
	clientId: string;
	secretExpiresOn: string;
	groups: GroupRef[];
	adminGroup: GroupRef | null;
	includeGuests: boolean;
	/** Typed, so that a half typed number can be told. */
	intervalMinutes: string;
	/** The client secret being typed, never saved with the settings. */
	secret: string;
}

const GUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;

export const isGuid = (value: string) => GUID.test(value.trim().toLowerCase());

/** `YYYY-MM-DD` that is a real day. */
export function isDate(value: string): boolean {
	if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return false;
	const date = new Date(`${value}T00:00:00Z`);
	return !Number.isNaN(date.getTime()) && date.toISOString().slice(0, 10) === value;
}

/** What the server stores, read as a draft; `names` tells the name of a group already read. */
export function draftOf(
	saved: Partial<EntraSettings> | Record<string, unknown>,
	names: Readonly<Record<string, string>> = {}
): EntraDraft {
	const s = saved as Partial<EntraSettings>;
	const ref = (id: string): GroupRef => ({ id, name: names[id] ?? '' });
	return {
		cloud: s.cloud ?? 'global',
		tenantId: s.tenantId ?? '',
		clientId: s.clientId ?? '',
		secretExpiresOn: s.secretExpiresOn ?? '',
		groups: (s.groups ?? []).map(ref),
		adminGroup: s.adminGroup ? ref(s.adminGroup) : null,
		includeGuests: s.includeGuests === true,
		intervalMinutes: String(s.intervalMinutes ?? DEFAULT_INTERVAL),
		secret: ''
	};
}

/** The body of PUT /admin/addons/entra/settings: the settings only, never the secret. */
export function bodyOf(draft: EntraDraft): EntraSettings {
	const interval = Number(draft.intervalMinutes.trim());
	return {
		cloud: draft.cloud,
		tenantId: draft.tenantId.trim().toLowerCase(),
		clientId: draft.clientId.trim().toLowerCase(),
		secretExpiresOn: draft.secretExpiresOn.trim(),
		groups: draft.groups.map((g) => g.id.toLowerCase()),
		adminGroup: draft.adminGroup ? draft.adminGroup.id.toLowerCase() : '',
		includeGuests: draft.includeGuests,
		intervalMinutes: Number.isFinite(interval) ? interval : Number.NaN
	};
}

/** The settings of the first time: nothing chosen, nothing claimed. */
const NOTHING = bodyOf(draftOf({}));

/** True when the draft is not the empty configuration (any field moved, a switch included). */
export function touched(draft: EntraDraft): boolean {
	return JSON.stringify(bodyOf(draft)) !== JSON.stringify(NOTHING);
}

/** True when the draft differs from what is saved (a typed secret counts). */
export function changed(draft: EntraDraft, saved: EntraDraft): boolean {
	return JSON.stringify(bodyOf(draft)) !== JSON.stringify(bodyOf(saved)) || draft.secret !== '';
}

/**
 * The fields to correct, by json key: the message key of each. A draft
 * either is the empty configuration (a sleeping component) or is complete: a
 * tenant, an application and at least one group. A switch, the interval or
 * a date alone cannot be saved from an empty configuration: it would be a
 * state that cannot work.
 */
export function validate(draft: EntraDraft): Record<string, string> {
	const body = bodyOf(draft);
	const errors: Record<string, string> = {};
	if (!ENTRA_CLOUDS.some((c) => c.value === body.cloud)) {
		errors.cloud = 'addon_entra_settings_cloud_invalid';
	}
	if (touched(draft)) {
		if (!isGuid(body.tenantId)) errors.tenantId = 'addon_entra_settings_tenant_invalid';
		if (!isGuid(body.clientId)) errors.clientId = 'addon_entra_settings_client_invalid';
		if (body.groups.length === 0) errors.groups = 'addon_entra_settings_groups_invalid';
	}
	if (body.groups.length > MAX_GROUPS) errors.groups = 'addon_entra_settings_groups_too_many';
	if (new Set(body.groups).size !== body.groups.length || !body.groups.every(isGuid)) {
		errors.groups = 'addon_entra_settings_groups_invalid';
	}
	if (body.adminGroup !== '' && !isGuid(body.adminGroup)) {
		errors.adminGroup = 'addon_entra_settings_group_invalid';
	}
	if (body.secretExpiresOn !== '' && !isDate(body.secretExpiresOn)) {
		errors.secretExpiresOn = 'addon_entra_settings_expiry_invalid';
	}
	if (
		!Number.isInteger(body.intervalMinutes) ||
		body.intervalMinutes < MIN_INTERVAL ||
		body.intervalMinutes > MAX_INTERVAL
	) {
		errors.intervalMinutes = 'addon_entra_settings_interval_range';
	}
	return errors;
}

/**
 * Changing the cloud, the tenant or the application erases the saved secret
 * on the server (it must never go to another tenant): said before "Save".
 */
export function secretMoved(draft: EntraDraft, saved: EntraDraft): boolean {
	const a = bodyOf(draft);
	const b = bodyOf(saved);
	return a.cloud !== b.cloud || a.tenantId !== b.tenantId || a.clientId !== b.clientId;
}

/** A group added to a list once: the same id is never listed twice. */
export function withGroup(groups: readonly GroupRef[], group: GroupRef): GroupRef[] {
	const id = group.id.toLowerCase();
	return groups.some((g) => g.id.toLowerCase() === id)
		? [...groups]
		: [...groups, { id, name: group.name }];
}

/** The source of an account for its badge: an Entra ID account is `source = 'ldap'` with `directoryKind = 'entra'`. */
export function badgeSourceOf(account: {
	source: 'local' | 'ldap' | 'oidc';
	directoryKind?: 'ldap' | 'entra';
}): 'local' | 'ldap' | 'oidc' | 'entra' {
	return account.source === 'ldap' && account.directoryKind === 'entra'
		? 'entra'
		: account.source;
}

export interface ProblemContext {
	permission?: string;
	group?: string;
	issuer?: string;
	/** The time of the next try, already written. */
	time?: string;
}

/** The sentence of each problem; the keys of `EntraProblem` are all here (the compiler checks). */
export function problemText(key: EntraProblem, context: ProblemContext = {}): string {
	const group = context.group || '…';
	const table: Record<EntraProblem, () => string> = {
		entra_tenant_unknown: m.entra_problem_tenant_unknown,
		entra_app_unknown: m.entra_problem_app_unknown,
		entra_secret_wrong: m.entra_problem_secret_wrong,
		entra_secret_expired: m.entra_problem_secret_expired,
		entra_no_secret: m.entra_problem_no_secret,
		entra_unreachable: m.entra_problem_unreachable,
		entra_scope_invalid: m.entra_problem_scope_invalid,
		entra_permission_missing: () =>
			context.permission
				? m.entra_problem_permission_missing({ permission: context.permission })
				: m.entra_problem_permission_missing_any(),
		entra_group_not_found: () => m.entra_problem_group_not_found({ group }),
		entra_group_hidden: () => m.entra_problem_group_hidden({ group }),
		entra_admin_group_missing: m.entra_problem_admin_group_missing,
		entra_admin_group_open: () => m.entra_problem_admin_group_open({ group }),
		entra_sso_missing: m.entra_problem_sso_missing,
		entra_sso_other_tenant: () =>
			m.entra_problem_sso_other_tenant({ issuer: context.issuer ?? '' }),
		entra_sso_no_profile: m.entra_problem_sso_no_profile,
		entra_throttled: () =>
			context.time
				? m.entra_problem_throttled({ time: context.time })
				: m.entra_problem_throttled_now(),
		entra_unavailable: m.entra_problem_unavailable,
		entra_bad_next_link: m.entra_problem_bad_next_link,
		entra_too_many_pages: m.entra_problem_too_many_pages,
		entra_page_too_large: m.entra_problem_page_too_large,
		entra_bad_answer: m.entra_problem_bad_answer,
		entra_too_many_people: m.entra_problem_too_many_people,
		entra_timeout: m.entra_problem_timeout,
		addon_entra_not_configured: m.entra_problem_not_configured,
		addon_entra_core: m.entra_problem_core
	};
	return (table[key] ?? (() => key))();
}
