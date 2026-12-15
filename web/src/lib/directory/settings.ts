import * as m from '#lib/paraglide/messages.js';

/*
 * The settings forms of the directory (`ldap`) and of single sign-on (`sso`)
 * as data (#306): one list of fields per component, the draft they edit,
 * what is sent, and what is checked before "Save". The form
 * (DirectorySettingsForm.svelte) draws any list; the checks are the same
 * as the server's (types.ts, "The settings screens of the directory"), so a
 * mistake is told before any call. A secret is never read back: only whether
 * one is saved.
 */

export type DirectoryAddonId = 'ldap' | 'sso';
export type FieldKind = 'text' | 'lines' | 'number' | 'pem' | 'bool' | 'secret' | 'select';

export interface FieldSpec {
	key: string;
	kind: FieldKind;
	label: () => string;
	hint?: () => string;
	required?: boolean;
	min?: number;
	max?: number;
	/** Changing it erases the saved secret (the server address, the issuer). */
	guardsSecret?: boolean;
	/** The message key shown when the field is wrong (the server's own keys for ldap). */
	error?: string;
	/** `select` only: the choices. */
	options?: readonly { value: string; label: () => string }[];
	/** Shown only when this is true of the draft (`disabledAttr` is LDAP only). */
	when?: (draft: Draft) => boolean;
}

export type Draft = Record<string, string | boolean>;

/*
 * The fields of the `ldap` component, as its own settings carry them
 * (types.ts, LdapSettings). The service password is not one of them: it goes
 * by PUT /addons/ldap/password, after the settings (see `bodyOf`, `secretOf`).
 */
export const LDAP_FIELDS: readonly FieldSpec[] = [
	{
		key: 'kind',
		kind: 'select',
		label: m.addon_ldap_kind_label,
		options: [
			{ value: 'ad', label: m.addon_ldap_kind_ad },
			{ value: 'ldap', label: m.addon_ldap_kind_ldap }
		]
	},
	{
		key: 'servers',
		kind: 'lines',
		label: m.addon_ldap_servers_label,
		hint: m.addon_ldap_servers_hint,
		required: true,
		guardsSecret: true,
		error: 'addon_ldap_settings_server_invalid'
	},
	{
		key: 'bindDn',
		kind: 'text',
		label: m.addon_ldap_bind_dn_label,
		hint: m.addon_ldap_bind_dn_hint,
		required: true,
		error: 'addon_ldap_settings_dn_invalid'
	},
	{ key: 'bindPassword', kind: 'secret', label: m.addon_ldap_bind_password_label },
	{ key: 'caCert', kind: 'pem', label: m.addon_ldap_ca_label, hint: m.addon_ldap_ca_hint },
	{
		key: 'userBase',
		kind: 'text',
		label: m.addon_ldap_user_base_label,
		required: true,
		error: 'addon_ldap_settings_dn_invalid'
	},
	{ key: 'userFilter', kind: 'text', label: m.addon_ldap_user_filter_label },
	{
		key: 'usernameAttr',
		kind: 'text',
		label: m.addon_ldap_name_attribute_label,
		hint: m.addon_ldap_name_attribute_hint
	},
	{ key: 'displayNameAttr', kind: 'text', label: m.addon_ldap_display_name_attribute_label },
	{ key: 'emailAttr', kind: 'text', label: m.addon_ldap_email_attribute_label },
	{
		key: 'idAttr',
		kind: 'select',
		label: m.addon_ldap_id_attribute_label,
		options: [
			{ value: 'objectGUID', label: () => 'objectGUID' },
			{ value: 'entryUUID', label: () => 'entryUUID' }
		]
	},
	{
		key: 'disabledAttr',
		kind: 'text',
		label: m.addon_ldap_disabled_attribute_label,
		hint: m.addon_ldap_disabled_attribute_hint,
		when: (draft) => draft.kind === 'ldap'
	},
	{
		key: 'groups',
		kind: 'lines',
		label: m.addon_ldap_groups_label,
		hint: m.addon_ldap_groups_hint
	},
	{
		key: 'adminGroup',
		kind: 'text',
		label: m.addon_ldap_admin_group_label,
		hint: m.addon_ldap_admin_group_hint
	},
	{
		key: 'intervalMinutes',
		kind: 'number',
		label: m.addon_ldap_interval_label,
		hint: m.addon_ldap_interval_hint,
		required: true,
		min: 15,
		max: 1440,
		error: 'addon_ldap_settings_interval_range'
	}
];

/*
 * The fields of the `sso` component, as its settings carry them (types.ts,
 * SsoSettings; internal/addons/sso/settings.go, Settings). The client secret
 * is not one of them: it goes by PUT /addons/sso/secret, after the settings.
 */
export const SSO_FIELDS: readonly FieldSpec[] = [
	{
		key: 'issuer',
		kind: 'text',
		label: m.addon_sso_issuer_label,
		hint: m.addon_sso_issuer_hint,
		required: true,
		guardsSecret: true,
		error: 'addon_sso_settings_issuer_https'
	},
	{ key: 'clientId', kind: 'text', label: m.addon_sso_client_id_label, required: true },
	{ key: 'clientSecret', kind: 'secret', label: m.addon_sso_client_secret_label },
	{
		key: 'accessGroup',
		kind: 'text',
		label: m.addon_sso_access_group_label,
		hint: m.addon_sso_access_group_hint
	},
	{
		key: 'allowedDomains',
		kind: 'lines',
		label: m.addon_sso_allowed_domains_label,
		hint: m.addon_sso_allowed_domains_hint
	},
	{
		key: 'buttonLabel',
		kind: 'text',
		label: m.addon_sso_button_label_label,
		hint: m.addon_sso_button_label_hint
	},
	{
		key: 'groupsClaim',
		kind: 'text',
		label: m.addon_sso_groups_claim_label,
		hint: m.addon_sso_groups_claim_hint
	},
	{
		key: 'usernameClaim',
		kind: 'text',
		label: m.addon_sso_username_claim_label,
		hint: m.addon_sso_username_claim_hint
	},
	{
		key: 'scopes',
		kind: 'lines',
		label: m.addon_sso_scopes_label,
		hint: m.addon_sso_scopes_hint
	},
	{ key: 'caCert', kind: 'pem', label: m.addon_sso_ca_label, hint: m.addon_sso_ca_hint },
	{
		key: 'linkedNoPassword',
		kind: 'bool',
		label: m.addon_sso_linked_no_password_label,
		hint: m.addon_sso_linked_no_password_hint
	}
];

export const fieldsOf = (id: DirectoryAddonId): readonly FieldSpec[] =>
	id === 'ldap' ? LDAP_FIELDS : SSO_FIELDS;

/** The key of the secret of a component, and the key that says one is saved. */
export const secretKey = (id: DirectoryAddonId) =>
	id === 'ldap' ? 'bindPassword' : 'clientSecret';
const secretSetKey = (id: DirectoryAddonId) => `${secretKey(id)}Set`;

const DEFAULTS: Record<DirectoryAddonId, Record<string, string | number | boolean | string[]>> = {
	ldap: {
		kind: 'ad',
		servers: [],
		bindDn: '',
		caCert: '',
		userBase: '',
		userFilter: '',
		usernameAttr: '',
		displayNameAttr: '',
		emailAttr: '',
		idAttr: 'objectGUID',
		disabledAttr: '',
		groups: [],
		adminGroup: '',
		intervalMinutes: 60
	},
	sso: {
		issuer: '',
		clientId: '',
		scopes: ['openid', 'profile', 'email'],
		caCert: '',
		usernameClaim: 'preferred_username',
		groupsClaim: 'groups',
		accessGroup: '',
		allowedDomains: [],
		buttonLabel: '',
		linkedNoPassword: false
	}
};

/** The stored settings with the defaults of what was never set. */
export function readSettings(
	id: DirectoryAddonId,
	stored: Record<string, unknown>
): Record<string, unknown> {
	return { ...DEFAULTS[id], ...stored };
}

/** What the form edits: lists as lines, numbers as text, the secret empty. */
export function draftOf(id: DirectoryAddonId, saved: Record<string, unknown>): Draft {
	const draft: Draft = {};
	for (const field of fieldsOf(id)) {
		const value = saved[field.key];
		if (field.kind === 'secret') draft[field.key] = '';
		else if (field.kind === 'bool') draft[field.key] = value === true;
		else if (field.kind === 'lines')
			draft[field.key] = Array.isArray(value) ? value.join('\n') : '';
		else draft[field.key] = value === undefined || value === null ? '' : String(value);
	}
	return draft;
}

const lines = (text: string) =>
	text
		.split('\n')
		.map((line) => line.trim())
		.filter((line) => line !== '');

/** The saved secret is erased by the server when the address or the issuer changed. */
export function secretMoved(
	id: DirectoryAddonId,
	draft: Draft,
	saved: Record<string, unknown>
): boolean {
	const guard = fieldsOf(id).find((field) => field.guardsSecret);
	if (!guard) return false;
	const now =
		guard.kind === 'lines' ? lines(String(draft[guard.key])) : String(draft[guard.key]).trim();
	const before = saved[guard.key];
	return (
		JSON.stringify(now) !==
		JSON.stringify(Array.isArray(before) ? before : String(before ?? ''))
	);
}

/** Whether a secret is saved and still valid with this draft. */
export const secretKept = (id: DirectoryAddonId, draft: Draft, saved: Record<string, unknown>) =>
	saved[secretSetKey(id)] === true && !secretMoved(id, draft, saved);

/**
 * The secret typed (the directory's service password, the SSO client
 * secret), or '' for none: it goes by its own route (PUT
 * /addons/ldap/password, /addons/sso/secret), never in the settings.
 */
export const secretOf = (id: DirectoryAddonId, draft: Draft): string =>
	typeof draft[secretKey(id)] === 'string' ? (draft[secretKey(id)] as string) : '';

/** The whole object PUT /admin/addons/{id}/settings takes: never the secret (`secretOf`). */
export function bodyOf(id: DirectoryAddonId, draft: Draft): Record<string, unknown> {
	const body: Record<string, unknown> = {};
	for (const field of fieldsOf(id)) {
		const value = draft[field.key];
		if (field.kind === 'secret') continue;
		if (field.kind === 'lines') body[field.key] = lines(String(value));
		else if (field.kind === 'number') body[field.key] = Number(String(value).trim());
		else if (field.kind === 'bool') body[field.key] = value === true;
		else body[field.key] = String(value).trim();
	}
	return body;
}

/** Whether the draft differs from what is saved. */
export function changed(
	id: DirectoryAddonId,
	draft: Draft,
	saved: Record<string, unknown>
): boolean {
	const first = draftOf(id, saved);
	return fieldsOf(id).some((field) => {
		if (field.kind === 'secret') return draft[field.key] !== '';
		if (field.kind === 'bool') return draft[field.key] !== first[field.key];
		return String(draft[field.key]).trim() !== String(first[field.key]).trim();
	});
}

/** The message key of what is wrong, by field; empty when the draft can be saved. */
export function validate(
	id: DirectoryAddonId,
	draft: Draft,
	saved: Record<string, unknown>,
	directoryGate = false
): Record<string, string> {
	const errors: Record<string, string> = {};
	for (const field of fieldsOf(id)) {
		const value = draft[field.key];
		const text = typeof value === 'string' ? value.trim() : '';
		const empty = `addon_${id}_settings_required`;
		const wrong = field.error ?? (id === 'ldap' ? 'addon_ldap_err_dn' : empty);
		if (field.when && !field.when(draft)) continue;
		if (field.kind === 'secret') {
			if (text === '' && !secretKept(id, draft, saved))
				errors[field.key] = `addon_${id}_err_secret_required`;
		} else if (field.kind === 'lines') {
			const found = lines(text);
			if (field.required && found.length === 0) errors[field.key] = empty;
			else if (
				field.key === 'servers' &&
				!found.every((line) => /^ldaps?:\/\/[^\s/]+$/.test(line))
			)
				errors[field.key] = wrong;
		} else if (field.kind === 'number') {
			const n = Number(text);
			if (
				text === '' ||
				!Number.isInteger(n) ||
				n < (field.min ?? 0) ||
				n > (field.max ?? Infinity)
			)
				errors[field.key] = wrong;
		} else if (field.kind === 'pem') {
			if (text !== '' && !text.includes('-----BEGIN CERTIFICATE-----'))
				errors[field.key] = `addon_${id}_settings_ca_invalid`;
		} else if (field.kind === 'text') {
			if (field.required && text === '') errors[field.key] = empty;
			else if (field.key === 'issuer' && !/^https:\/\/[^\s]+$/.test(text))
				errors[field.key] = wrong;
		}
	}
	// Closed by default, as the server: a provider lets nobody in without an
	// access group or accepted domains (addon_sso_settings_open), unless
	// Entra ID is added or being added: its sync is then the gate (owner's
	// decision, 2026-12-15).
	if (id === 'sso' && !directoryGate && openSSO(draft))
		errors.accessGroup ??= 'addon_sso_settings_open';
	return errors;
}

/** SSO settings with a provider but neither an access group nor accepted domains. */
export function openSSO(draft: Draft): boolean {
	return (
		String(draft.issuer ?? '').trim() !== '' &&
		String(draft.clientId ?? '').trim() !== '' &&
		String(draft.accessGroup ?? '').trim() === '' &&
		lines(String(draft.allowedDomains ?? '')).length === 0
	);
}
