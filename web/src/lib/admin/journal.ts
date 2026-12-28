import type { AuditArea, AuditEvent } from '#lib/api/types.ts';
import { textOf } from '#lib/addons/text.ts';
import { formatBytes } from '#lib/i18n/format.ts';
import { describeBackupEvent } from './journal-backup.ts';
import * as m from '#lib/paraglide/messages.js';
import { getLocale, type Locale } from '#lib/paraglide/runtime.js';

/*
 * Administration > Journal (#277): an event of the audit log told in one
 * sentence, in the language of the interface. A pure function of the event
 * (and the locale): the page only shows what it returns.
 *
 * The server writes a closed list of actions with a closed list of detail
 * keys (types.ts, "Teams: the audit log"), but a newer server may know an
 * action this build does not, and a detail may be missing: every branch
 * falls back to a plainer sentence, and an unknown action to the generic
 * one (who, the action's own name, what it was done to). Nothing here throws.
 */

/** The filter "Kind of action", in the order of the menu. */
export const AUDIT_AREAS: readonly AuditArea[] = [
	'auth',
	'user',
	'group',
	'space',
	'node',
	'link',
	'token',
	'account',
	'setting',
	'storage',
	'mount',
	'addon',
	'share',
	'directory',
	'upload',
	'backup'
];

/** The name of an area in the "Kind of action" menu. */
export function areaLabel(area: AuditArea, locale: Locale = getLocale()): string {
	const o = { locale };
	switch (area) {
		case 'auth':
			return m.journal_area_auth({}, o);
		case 'user':
			return m.journal_area_user({}, o);
		case 'group':
			return m.journal_area_group({}, o);
		case 'space':
			return m.journal_area_space({}, o);
		case 'node':
			return m.journal_area_node({}, o);
		case 'link':
			return m.journal_area_link({}, o);
		case 'token':
			return m.journal_area_token({}, o);
		case 'setting':
			return m.journal_area_setting({}, o);
		case 'storage':
			return m.journal_area_storage({}, o);
		case 'mount':
			return m.journal_area_mount({}, o);
		case 'addon':
			return m.journal_area_addon({}, o);
		case 'share':
			return m.journal_area_share({}, o);
		case 'directory':
			return m.journal_area_directory({}, o);
		case 'account':
			return m.journal_area_account({}, o);
		case 'upload':
			return m.journal_area_upload({}, o);
		case 'backup':
			return m.journal_area_backup({}, o);
	}
}

const dayFormats = new Map<string, Intl.DateTimeFormat>();
const timeFormats = new Map<string, Intl.DateTimeFormat>();

/** The day and the time of an event ("25 nov. 2026", "14:05"), each built once per locale. */
export function eventWhen(at: string, locale: Locale = getLocale()): { day: string; time: string } {
	const date = new Date(at);
	if (Number.isNaN(date.getTime())) return { day: at, time: '' };
	let day = dayFormats.get(locale);
	if (!day) {
		day = new Intl.DateTimeFormat(locale, { dateStyle: 'medium' });
		dayFormats.set(locale, day);
	}
	let time = timeFormats.get(locale);
	if (!time) {
		time = new Intl.DateTimeFormat(locale, { timeStyle: 'short' });
		timeFormats.set(locale, time);
	}
	return { day: day.format(date), time: time.format(date) };
}

/** The `to` of the filter for a last day typed by a person: the contract excludes `to`, so it is the next day. */
export function dayAfter(day: string): string {
	const time = Date.parse(`${day}T00:00:00Z`);
	if (Number.isNaN(time)) return '';
	return new Date(time + 86_400_000).toISOString().slice(0, 10);
}

/** A setting's name as a sentence reads it; an unknown one keeps its key, without quotes. */
export function settingName(key: string, locale: Locale = getLocale()): string {
	const o = { locale };
	switch (key) {
		case 'audit_retention_days':
			return m.journal_setting_name_audit_retention_days({}, o);
		case 'role':
			return m.journal_setting_name_role({}, o);
		case 'link_permission':
			return m.journal_setting_name_link_permission({}, o);
		case 'link_creation_default':
			return m.journal_setting_name_link_creation_default({}, o);
		case 'display_name':
			return m.journal_setting_name_display_name({}, o);
		case 'max_note_kib':
			return m.journal_setting_name_max_note_kib({}, o);
		case 'home_disk_for_quota_users':
			return m.journal_setting_name_home_disk_for_quota_users({}, o);
		case 'server_time_zone':
			return m.journal_setting_name_server_time_zone({}, o);
		case 'server_time_zone_machine':
			return m.journal_setting_name_server_time_zone_machine({}, o);
		case 'server_time_zone_chosen':
			return m.journal_setting_name_server_time_zone_chosen({}, o);
		default:
			return m.journal_setting_name_other({ key }, o);
	}
}

/** A number of the details, 0 when absent. */
const countOf = (value: unknown): number => (typeof value === 'number' ? value : 0);

/** Why an SSO sign-in was refused, in words (SsoRefusal); an unknown reason as is. */
function ssoReason(reason: string, locale: Locale): string {
	const o = { locale };
	switch (reason) {
		case 'access_group':
			return m.journal_sso_reason_access_group({}, o);
		case 'domain':
			return m.journal_sso_reason_domain({}, o);
		case 'groups_overage':
			return m.journal_sso_reason_groups_overage({}, o);
		case 'groups_missing':
			return m.journal_sso_reason_groups_missing({}, o);
		case 'claim_type':
			return m.journal_sso_reason_claim_type({}, o);
		case 'provider_unreachable':
			return m.journal_sso_reason_provider_unreachable({}, o);
		case 'token_invalid':
			return m.journal_sso_reason_token_invalid({}, o);
		case 'to_link':
			return m.journal_sso_reason_to_link({}, o);
		case 'link_session':
			return m.journal_sso_reason_link_session({}, o);
		case 'link_disabled':
			return m.journal_sso_reason_link_disabled({}, o);
		case 'link_password':
			return m.journal_sso_reason_link_password({}, o);
		case 'link_taken':
			return m.journal_sso_reason_link_taken({}, o);
		case 'link_stale_login':
			return m.journal_sso_reason_link_stale_login({}, o);
		case 'link_issuer':
			return m.journal_sso_reason_link_issuer({}, o);
		case 'confirm_identity':
			return m.journal_sso_reason_confirm_identity({}, o);
		case 'confirm_session':
			return m.journal_sso_reason_confirm_session({}, o);
		case 'confirm_disabled':
			return m.journal_sso_reason_confirm_disabled({}, o);
		case 'confirm_password':
			return m.journal_sso_reason_confirm_password({}, o);
		case 'confirm_stale_login':
			return m.journal_sso_reason_confirm_stale_login({}, o);
		case 'entra_disabled':
			return m.journal_sso_reason_entra_disabled({}, o);
		case 'entra_gone':
			return m.journal_sso_reason_entra_gone({}, o);
		case 'entra_account_linked':
			return m.journal_sso_reason_entra_account_linked({}, o);
		case 'entra_not_entra':
			return m.journal_sso_reason_entra_not_entra({}, o);
		case 'entra_not_synced':
			return m.journal_sso_reason_entra_not_synced({}, o);
		case 'entra_no_oid':
			return m.journal_sso_reason_entra_no_oid({}, o);
		case 'entra_oid_mismatch':
			return m.journal_sso_reason_entra_oid_mismatch({}, o);
		default:
			return reason;
	}
}

/** The day of the Entra ID client secret's expiry, as the journal says it; anything else as is. */
function entraDay(day: string, locale: Locale): string {
	if (!/^\d{4}-\d{2}-\d{2}$/.test(day)) return day;
	const at = new Date(day + 'T00:00:00Z');
	if (Number.isNaN(at.getTime())) return day;
	return new Intl.DateTimeFormat(locale, { dateStyle: 'long', timeZone: 'UTC' }).format(at);
}

/** Why a folder was locked by the Windows rights import, in the preview's words; an unknown code as is. */
function lockedReason(reason: string, locale: Locale): string {
	const o = { locale };
	switch (reason) {
		case 'deny_group':
			return m.ntfsimport_manual_deny_group({}, o);
		case 'deny_unknown':
			return m.ntfsimport_manual_deny_unknown({}, o);
		case 'deny_via_group':
			return m.ntfsimport_manual_deny_via_group({}, o);
		case 'invalid_rule':
			return m.ntfsimport_manual_invalid_rule({}, o);
		default:
			return reason;
	}
}

/** A setting's value as a sentence reads it: the words of a right or a role, else as is. */
function settingValue(value: string, locale: Locale): string {
	const o = { locale };
	switch (value) {
		case 'default':
			return m.journal_value_default({}, o);
		case 'allowed':
			return m.journal_value_allowed({}, o);
		case 'forbidden':
			return m.journal_value_forbidden({}, o);
		case 'admin':
			return m.journal_value_admin({}, o);
		case 'user':
			return m.journal_value_user({}, o);
		default:
			return value;
	}
}

/** The day a waiting lowering of the retention takes effect, as the page says it. */
export function retentionPendingDay(iso: string, locale: Locale = getLocale()): string {
	return new Intl.DateTimeFormat(locale, { dateStyle: 'long' }).format(new Date(iso));
}

/** Whether `days` is a retention the server takes: a whole number of days, 30 to 3650. */
export function retentionValid(days: string): boolean {
	if (!/^\d+$/u.test(days.trim())) return false;
	const n = Number(days);
	return n >= 30 && n <= 3650;
}

type Details = AuditEvent['details'];

function text(value: unknown): string {
	if (typeof value === 'string') return value;
	if (typeof value === 'number' || typeof value === 'boolean') return String(value);
	return '';
}

/** The access level words of the permissions dialog; a level this build does not know is shown as it is. */
export function levelLabel(level: string, locale: Locale = getLocale()): string {
	const o = { locale };
	switch (level) {
		case 'none':
			return m.access_level_none({}, o);
		case 'drop':
			return m.access_level_drop({}, o);
		case 'read':
			return m.access_level_read({}, o);
		case 'write':
			return m.access_level_write({}, o);
		case 'full':
			return m.access_level_full({}, o);
		default:
			return level;
	}
}

/**
 * The name the list shows for who did it: a drop link's visitor names the
 * link, else "Someone" when nobody was signed in.
 */
export function actorName(event: AuditEvent, locale: Locale = getLocale()): string {
	if (!event.actor && event.action === 'upload.refused' && event.target?.kind === 'link') {
		return m.journal_link_visitor(
			{ link: event.target.label || `#${event.target.id}` },
			{ locale }
		);
	}
	return event.actor?.name || m.journal_someone({}, { locale });
}

/** The one sentence of an event, for the list of the Journal. */
export function describeEvent(event: AuditEvent, locale: Locale = getLocale()): string {
	const o = { locale };
	const d: Details = event.details ?? {};
	const actor = actorName(event, locale);
	const target = event.target?.label || (event.target ? `#${event.target.id}` : '');
	// Whether the action was done to the actor themself (their own password, their own code).
	const self =
		!event.target ||
		(event.actor !== null &&
			(event.target.id === String(event.actor.id) ||
				event.target.label === event.actor.name));
	const generic = () =>
		target
			? m.journal_generic_target({ actor, action: event.action, target }, o)
			: m.journal_generic({ actor, action: event.action }, o);

	/** " (old → new)" when the event tells what a named setting went from and to. */
	const change = () => {
		if (!('old' in d) && !('new' in d)) return '';
		const empty = m.journal_value_empty({}, o);
		return m.journal_change(
			{
				old: settingValue(text(d.old), locale) || empty,
				new: settingValue(text(d.new), locale) || empty
			},
			o
		);
	};

	/** What a quota event adds: the alert threshold and what happens when the space is full. */
	const quotaExtras = () => {
		const parts: string[] = [];
		if (typeof d.percent === 'number') {
			parts.push(m.journal_quota_percent({ percent: d.percent }, o));
		}
		if (d.mode === 'block') parts.push(m.journal_quota_mode_block({}, o));
		else if (d.mode === 'warn') parts.push(m.journal_quota_mode_warn({}, o));
		return parts.length > 0 ? m.journal_parens({ text: parts.join(', ') }, o) : '';
	};

	/** A quota set, lifted or removed, for a person, a group or a space. */
	const quota = (kind: 'user' | 'group' | 'space') => {
		const p = { actor, target };
		const bytes = typeof d.new_bytes === 'number' ? d.new_bytes : null;
		let sentence: string;
		if (d.unlimited === true) {
			sentence =
				kind === 'user'
					? m.journal_quota_user_unlimited(p, o)
					: kind === 'group'
						? m.journal_quota_group_unlimited(p, o)
						: m.journal_quota_space_unlimited(p, o);
		} else if (bytes !== null) {
			const q = { ...p, size: formatBytes(bytes, locale) };
			sentence =
				kind === 'user'
					? m.journal_quota_user_set(q, o)
					: kind === 'group'
						? m.journal_quota_group_set(q, o)
						: m.journal_quota_space_set(q, o);
		} else {
			sentence =
				kind === 'user'
					? m.journal_quota_user_removed(p, o)
					: kind === 'group'
						? m.journal_quota_group_removed(p, o)
						: m.journal_quota_space_removed(p, o);
		}
		return sentence + quotaExtras();
	};

	/** space.access and node.access: a level given, changed or taken back, for a group or a person. */
	const access = (place: 'space' | 'node') => {
		if (place === 'node' && d.kind === 'inherit') {
			return d.enabled === false
				? m.journal_node_inherit_off({ actor, target }, o)
				: m.journal_node_inherit_on({ actor, target }, o);
		}
		const who = text(d.group) || text(d.member);
		const space = place === 'space';
		if (!who) {
			return space
				? m.journal_space_access_any({ actor, target }, o)
				: m.journal_node_access_any({ actor, target }, o);
		}
		const oldLevel = text(d.old_level);
		const newLevel = text(d.new_level);
		if (!newLevel || newLevel === 'none') {
			return space
				? m.journal_space_access_removed({ actor, who, target }, o)
				: m.journal_node_access_removed({ actor, who, target }, o);
		}
		const level = levelLabel(newLevel, locale);
		if (!oldLevel) {
			return space
				? m.journal_space_access_added({ actor, who, target, level }, o)
				: m.journal_node_access_added({ actor, who, target, level }, o);
		}
		const q = { actor, who, target, old: levelLabel(oldLevel, locale), new: level };
		return space ? m.journal_space_access_changed(q, o) : m.journal_node_access_changed(q, o);
	};

	switch (event.action) {
		case 'auth.login':
			return d.kind === 'two_factor'
				? m.journal_auth_login_two_factor({ actor }, o)
				: m.journal_auth_login({ actor }, o);
		case 'auth.login_failed':
			if (d.reason === 'unknown_name') return m.journal_auth_login_failed_unknown_name({}, o);
			if (!event.actor) return m.journal_auth_login_failed_nobody({}, o);
			switch (d.reason) {
				case 'wrong_password':
					return m.journal_auth_login_failed_wrong_password({ actor }, o);
				case 'disabled':
					return m.journal_auth_login_failed_disabled({ actor }, o);
				case 'wrong_code':
					return m.journal_auth_login_failed_wrong_code({ actor }, o);
				case 'sso_required':
					return m.journal_auth_login_failed_sso_required({ actor }, o);
				default:
					return m.journal_auth_login_failed({ actor }, o);
			}
		case 'auth.logout':
			return m.journal_auth_logout({ actor }, o);
		case 'auth.password_change':
			return self
				? m.journal_auth_password_change_self({ actor }, o)
				: m.journal_auth_password_change_other({ actor, target }, o);
		case 'auth.two_factor_on':
			if (d.reason === 'recovery_codes') return m.journal_auth_recovery_codes({ actor }, o);
			return self
				? m.journal_auth_two_factor_on_self({ actor }, o)
				: m.journal_auth_two_factor_on_other({ actor, target }, o);
		case 'auth.two_factor_off':
			return self
				? m.journal_auth_two_factor_off_self({ actor }, o)
				: m.journal_auth_two_factor_off_other({ actor, target }, o);

		case 'user.create':
			return d.level === 'admin'
				? m.journal_user_create_admin({ actor, target }, o)
				: m.journal_user_create({ actor, target }, o);
		case 'user.update': {
			const setting = text(d.setting);
			return setting
				? m.journal_user_update_setting(
						{ actor, target, setting: settingName(setting, locale) },
						o
					) + change()
				: m.journal_user_update({ actor, target }, o);
		}
		case 'user.password_reset':
			return m.journal_user_password_reset({ actor, target }, o);
		case 'user.disable':
			return m.journal_user_disable({ actor, target }, o);
		case 'user.enable':
			return m.journal_user_enable({ actor, target }, o);
		case 'user.delete':
			return m.journal_user_delete({ actor, target }, o);
		case 'user.delete_started':
			return m.journal_user_delete_started({ actor, target }, o);
		case 'user.quota':
			return quota('user');
		case 'group.quota':
			return quota('group');
		case 'group.update': {
			const setting = text(d.setting);
			return setting
				? m.journal_group_update_setting(
						{ actor, target, setting: settingName(setting, locale) },
						o
					) + change()
				: generic();
		}
		case 'space.quota':
			return quota('space');

		case 'group.create':
			return m.journal_group_create({ actor, target: text(d.name) || target }, o);
		case 'group.rename':
			return m.journal_group_rename(
				{ actor, old: text(d.old_name) || target, new: text(d.new_name) || target },
				o
			);
		case 'group.delete':
			return m.journal_group_delete({ actor, target }, o);
		case 'group.member_add':
			return m.journal_group_member_add({ actor, member: text(d.member), target }, o);
		case 'group.member_remove':
			return m.journal_group_member_remove({ actor, member: text(d.member), target }, o);

		case 'space.create':
			return m.journal_space_create({ actor, target: text(d.name) || target }, o);
		case 'space.rename':
			return m.journal_space_rename(
				{ actor, old: text(d.old_name) || target, new: text(d.new_name) || target },
				o
			);
		case 'space.delete':
			return m.journal_space_delete({ actor, target }, o);
		case 'space.restore':
			return m.journal_space_restore({ actor, target }, o);
		case 'space.purge':
			return m.journal_space_purge({ actor, target }, o);
		case 'space.access':
			return access('space');
		case 'node.access':
			return access('node');

		case 'link.create':
			return m.journal_link_create({ actor, target }, o);
		case 'link.update':
			return m.journal_link_update({ actor, target }, o);
		case 'link.disable':
			return m.journal_link_disable({ actor, target }, o);

		case 'token.create':
		case 'token.revoke': {
			const member = text(d.member);
			const created = event.action === 'token.create';
			const sentence = member
				? created
					? m.journal_token_create_for({ actor, target, member }, o)
					: m.journal_token_revoke_of({ actor, target, member }, o)
				: created
					? m.journal_token_create({ actor, target }, o)
					: m.journal_token_revoke({ actor, target }, o);
			const scope = text(d.scope);
			return created && scope ? sentence + m.journal_parens({ text: scope }, o) : sentence;
		}

		case 'setting.update': {
			const setting = text(d.setting);
			if (setting === 'base_url') {
				// Orrby's address (#95): the route has an actor, the rescue command
				// on the server (`orrby admin reset-address`) has reason "command".
				const empty = m.journal_value_empty({}, o);
				const p = { old: text(d.old) || empty, new: text(d.new) || empty };
				return d.reason === 'command'
					? m.journal_base_url_cleared_by_command(p, o)
					: m.journal_base_url_update({ actor, ...p }, o);
			}
			return setting
				? m.journal_setting_update({ actor, setting: settingName(setting, locale) }, o) +
						change()
				: m.journal_setting_update_any({ actor }, o);
		}
		case 'setting.file_type_add':
		case 'setting.file_type_remove': {
			const pattern = text(d.pattern);
			if (!pattern) return generic();
			const effect =
				d.effect === 'allow'
					? m.journal_effect_allow({}, o)
					: d.effect === 'deny'
						? m.journal_effect_deny({}, o)
						: '';
			const scope =
				d.scope === 'server'
					? m.journal_scope_server({}, o)
					: d.scope === 'space'
						? m.journal_scope_space({}, o)
						: d.scope === 'group'
							? m.journal_scope_group({}, o)
							: '';
			const rule =
				[effect, pattern].filter(Boolean).join(' ') +
				(scope ? m.journal_parens({ text: scope }, o) : '');
			return event.action === 'setting.file_type_add'
				? m.journal_file_type_add({ actor, rule }, o)
				: m.journal_file_type_remove({ actor, rule }, o);
		}
		case 'setting.setup':
			return m.journal_setting_setup({ actor }, o);

		case 'storage.update':
			switch (d.kind) {
				case 's3_keys':
					return m.journal_storage_s3_keys({ actor }, o);
				case 'vault_reset':
					return d.reason === 'failed'
						? m.journal_storage_vault_reset_failed({ actor }, o)
						: m.journal_storage_vault_reset({ actor }, o);
				default:
					return m.journal_storage_update({ actor }, o);
			}

		// 1.10.0, the move of the storage: the kinds and the target's bucket,
		// never an endpoint, a prefix nor a key.
		case 'storage.move_started':
		case 'storage.move_paused':
		case 'storage.move_resumed':
		case 'storage.move_problems_approved':
		case 'storage.move_cancelled':
		case 'storage.move_failed':
		case 'storage.move_switched':
		case 'storage.old_erased':
		case 'storage.old_forgotten': {
			const kind = (value: unknown, bucket?: unknown): string => {
				if (value === 'local') return m.journal_storage_kind_local({}, o);
				if (value !== 's3') return text(value);
				return text(bucket)
					? m.journal_storage_kind_s3_bucket({ bucket: text(bucket) }, o)
					: m.journal_storage_kind_s3({}, o);
			};
			const reasons: Record<string, () => string> = {
				outage: () => m.journal_storage_reason_outage({}, o),
				disk_full: () => m.journal_storage_reason_disk_full({}, o),
				no_space: () => m.journal_storage_reason_no_space({}, o),
				freeze_timeout: () => m.journal_storage_reason_freeze_timeout({}, o),
				vault_locked: () => m.journal_storage_reason_vault_locked({}, o),
				erase_failed: () => m.journal_storage_reason_erase_failed({}, o),
				current_incomplete: () => m.journal_storage_reason_current_incomplete({}, o),
				old_in_use: () => m.journal_storage_reason_old_in_use({}, o)
			};
			const reason = text(d.reason);
			const why = reason ? m.journal_parens({ text: reasons[reason]?.() ?? reason }, o) : '';
			const size =
				typeof d.bytes === 'number'
					? m.journal_parens({ text: formatBytes(d.bytes, locale) }, o)
					: '';
			switch (event.action) {
				case 'storage.move_started':
					return m.journal_storage_move_started(
						{ actor, from: kind(d.from), to: kind(d.to, d.toBucket), detail: size },
						o
					);
				case 'storage.move_paused':
					return reason === 'admin'
						? m.journal_storage_move_paused_admin({ actor }, o)
						: m.journal_storage_move_paused({ detail: why }, o);
				case 'storage.move_resumed':
					return m.journal_storage_move_resumed({ actor }, o);
				case 'storage.move_problems_approved':
					return m.journal_storage_move_problems_approved(
						{ actor, count: countOf(d.problems) },
						o
					);
				case 'storage.move_cancelled':
					return d.by === 'command'
						? m.journal_storage_move_cancelled_command({}, o)
						: m.journal_storage_move_cancelled({ actor }, o);
				case 'storage.move_failed':
					return m.journal_storage_move_failed({ detail: why }, o);
				case 'storage.move_switched':
					return m.journal_storage_move_switched(
						{ from: kind(d.from), to: kind(d.to), detail: size },
						o
					);
				case 'storage.old_erased':
					return m.journal_storage_old_erased({ kind: kind(d.kind) }, o);
				default:
					return m.journal_storage_old_forgotten(
						{ actor, kind: kind(d.kind), detail: why },
						o
					);
			}
		}
		// 1.12.0, the encryption of the files in the bucket: counts, words
		// and the key's id (a fingerprint), never a key.
		case 'storage.files_encryption_started':
		case 'storage.files_decryption_started':
		case 'storage.files_crypt_paused':
		case 'storage.files_crypt_resumed':
		case 'storage.files_encryption_finished':
		case 'storage.files_decryption_finished':
		case 'storage.files_crypt_problems_approved':
		case 'storage.files_key_exported':
		case 'storage.files_key_imported':
		case 'storage.files_key_refused': {
			const reasons: Record<string, () => string> = {
				service_down: () => m.journal_storage_files_reason_service_down({}, o),
				key_locked: () => m.journal_storage_files_reason_key_locked({}, o),
				problems: () => m.journal_storage_files_reason_problems({}, o),
				files_encrypted: () => m.journal_storage_files_reason_files_encrypted({}, o),
				recovery_key_invalid: () =>
					m.journal_storage_files_reason_recovery_key_invalid({}, o),
				recovery_key_mismatch: () =>
					m.journal_storage_files_reason_recovery_key_mismatch({}, o)
			};
			const reason = text(d.reason);
			const why = reason ? m.journal_parens({ text: reasons[reason]?.() ?? reason }, o) : '';
			const size =
				typeof d.bytes === 'number'
					? m.journal_parens({ text: formatBytes(d.bytes, locale) }, o)
					: '';
			const decrypt = d.direction === 'decrypt';
			const keyId = text(d.keyId);
			switch (event.action) {
				case 'storage.files_encryption_started':
					return m.journal_storage_files_encryption_started({ actor, detail: size }, o);
				case 'storage.files_decryption_started':
					return m.journal_storage_files_decryption_started({ actor, detail: size }, o);
				case 'storage.files_crypt_paused':
					if (reason === 'admin') {
						return decrypt
							? m.journal_storage_files_decryption_paused_admin({ actor }, o)
							: m.journal_storage_files_encryption_paused_admin({ actor }, o);
					}
					return decrypt
						? m.journal_storage_files_decryption_paused({ detail: why }, o)
						: m.journal_storage_files_encryption_paused({ detail: why }, o);
				case 'storage.files_crypt_resumed':
					if (d.by === 'boot') {
						return decrypt
							? m.journal_storage_files_decryption_resumed_boot({}, o)
							: m.journal_storage_files_encryption_resumed_boot({}, o);
					}
					return decrypt
						? m.journal_storage_files_decryption_resumed({ actor }, o)
						: m.journal_storage_files_encryption_resumed({ actor }, o);
				case 'storage.files_encryption_finished':
					return m.journal_storage_files_encryption_finished({ detail: size }, o);
				case 'storage.files_decryption_finished':
					return reason === 'restored_to_local'
						? m.journal_storage_files_decryption_finished_restore({}, o)
						: m.journal_storage_files_decryption_finished({ detail: size }, o);
				case 'storage.files_crypt_problems_approved':
					return m.journal_storage_files_crypt_problems_approved(
						{ actor, count: countOf(d.problems) },
						o
					);
				case 'storage.files_key_exported':
					if (d.by === 'command') {
						return m.journal_storage_files_key_exported_command({ keyId }, o);
					}
					return d.by === 'setup'
						? m.journal_storage_files_key_exported_setup({ actor, keyId }, o)
						: m.journal_storage_files_key_exported({ actor, keyId }, o);
				case 'storage.files_key_imported':
					return m.journal_storage_files_key_imported({ keyId }, o);
				default:
					return m.journal_storage_files_key_refused({ detail: why }, o);
			}
		}
		case 'mount.add':
			return (
				m.journal_mount_add({ actor, target: text(d.name) || target }, o) +
				(d.read_only === true
					? m.journal_parens({ text: m.journal_read_only({}, o) }, o)
					: '')
			);
		case 'mount.update':
			return text(d.old_name) && text(d.new_name)
				? m.journal_mount_rename({ actor, old: text(d.old_name), new: text(d.new_name) }, o)
				: m.journal_mount_update({ actor, target }, o);
		case 'mount.remove':
			return m.journal_mount_remove({ actor, target }, o);
		case 'addon.add':
			return m.journal_addon_add({ actor, target }, o);
		case 'addon.remove':
			return m.journal_addon_remove({ actor, target }, o);
		case 'addon.update': {
			const setting = text(d.setting);
			return setting
				? m.journal_addon_update_setting(
						{ actor, target, setting: settingName(setting, locale) },
						o
					) + change()
				: m.journal_addon_update({ actor, target }, o);
		}
		case 'addon.access': {
			// One line per change of who can use a component (#78): the mode,
			// or a group or an account let in or left out. The component is named
			// by its name ("Reminders"), not by its identifier.
			const component = textOf(
				`addon_${event.target?.kind === 'addon' ? event.target.id : target}_name`,
				target,
				undefined,
				o
			);
			if (d.kind === 'everyone' && typeof d.new === 'boolean') {
				return d.new
					? m.journal_addon_access_everyone_on({ actor, target: component }, o)
					: m.journal_addon_access_everyone_off({ actor, target: component }, o);
			}
			const added = d.new === 'allowed' && d.old !== 'allowed';
			const removed = d.old === 'allowed' && d.new !== 'allowed';
			const group = d.kind === 'group' ? text(d.group) : '';
			const who = d.kind === 'user' ? text(d.member) : '';
			if (group && (added || removed)) {
				return added
					? m.journal_addon_access_group_added({ actor, target: component, group }, o)
					: m.journal_addon_access_group_removed({ actor, target: component, group }, o);
			}
			if (who && (added || removed)) {
				return added
					? m.journal_addon_access_user_added({ actor, target: component, who }, o)
					: m.journal_addon_access_user_removed({ actor, target: component, who }, o);
			}
			return m.journal_addon_access({ actor, target: component }, o);
		}
		case 'share.update':
		case 'share.forget': {
			// A calendar or a list shared (1.9.0): the object is named by its
			// id only in the details (its name is personal data), so the line
			// names the component and the entry that changed.
			const addon = textOf(
				`addon_${event.target?.kind === 'addon' ? event.target.id : target}_name`,
				target,
				undefined,
				o
			);
			if (event.action === 'share.forget') {
				const count = typeof d.count === 'number' ? d.count : 0;
				return m.journal_share_forget({ actor, addon, count }, o);
			}
			const level = (v: unknown) =>
				v === 'read'
					? m.journal_share_level_read({}, o)
					: v === 'edit'
						? m.journal_share_level_edit({}, o)
						: '';
			const who =
				d.kind === 'group' && text(d.group)
					? m.journal_share_group({ name: text(d.group) }, o)
					: d.kind === 'user'
						? text(d.member)
						: '';
			let detail = '';
			if (who && !level(d.old) && level(d.new)) {
				detail = m.journal_share_added({ who, level: level(d.new) }, o);
			} else if (who && level(d.old) && !level(d.new)) {
				detail = m.journal_share_removed({ who }, o);
			} else if (who && level(d.old) && level(d.new)) {
				detail = m.journal_share_changed({ who, old: level(d.old), new: level(d.new) }, o);
			}
			return (
				m.journal_share_update({ actor, addon }, o) +
				(detail ? m.journal_parens({ text: detail }, o) : '')
			);
		}

		case 'account.import':
			return m.journal_account_import({ actor }, o);
		case 'account.export':
			return d.reason
				? m.journal_account_export_cut({ actor }, o)
				: m.journal_account_export({ actor }, o);

		case 'directory.admin_granted':
			return m.journal_directory_admin_granted({ target }, o);
		case 'directory.admin_revoked':
			return m.journal_directory_admin_revoked({ target }, o);
		case 'directory.conflict_ignored':
			return m.journal_directory_conflict_ignored({ actor, name: text(d.name) || target }, o);
		case 'directory.conflict_linked':
			// An account the SSO created also lost its identities (count).
			return countOf(d.count) > 0
				? m.journal_directory_conflict_linked_sso(
						{ actor, target, name: text(d.name), count: countOf(d.count) },
						o
					)
				: m.journal_directory_conflict_linked({ actor, target, name: text(d.name) }, o);
		case 'directory.sync_run':
			return countOf(d.held) > 0
				? m.journal_directory_sync_run_held({ actor }, o)
				: m.journal_directory_sync_run(
						{
							actor,
							created: countOf(d.created),
							updated: countOf(d.updated),
							disabled: countOf(d.disabled),
							groupsCreated: countOf(d.groups_created),
							groupsUpdated: countOf(d.groups_updated)
						},
						o
					);
		case 'directory.sync_held':
			return m.journal_directory_sync_held({ count: countOf(d.count) }, o);
		case 'directory.sync_forced':
			return m.journal_directory_sync_forced({ actor, count: countOf(d.count) }, o);
		case 'directory.sso_refused':
			// The person refused, when the token named them (v0.7).
			return text(d.name)
				? m.journal_directory_sso_refused_named(
						{ name: text(d.name), reason: ssoReason(text(d.reason), locale) },
						o
					)
				: m.journal_directory_sso_refused({ reason: ssoReason(text(d.reason), locale) }, o);
		case 'directory.sso_linked':
			return text(d.name)
				? m.journal_directory_sso_linked_named({ actor, name: text(d.name) }, o)
				: m.journal_directory_sso_linked({ actor }, o);
		case 'directory.sso_unlinked':
			return m.journal_directory_sso_unlinked({ actor }, o);
		case 'directory.ldap_tested':
			return (
				m.journal_directory_ldap_tested({ actor }, o) +
				(text(d.target) ? m.journal_parens({ text: text(d.target) }, o) : '')
			);
		case 'directory.ldap_secret_set':
			return m.journal_directory_ldap_secret_set({ actor }, o);
		case 'directory.ldap_secret_cleared':
			return d.reason === 'settings_changed'
				? m.journal_directory_ldap_secret_moved({}, o)
				: m.journal_directory_ldap_secret_cleared({ actor }, o);
		case 'directory.sso_linked_auto':
			return m.journal_directory_sso_linked_auto({ target }, o);
		case 'directory.sso_relinked_auto':
			return m.journal_directory_sso_relinked_auto(
				{ target, name: text(d.name), oldName: text(d.old_name) },
				o
			);
		case 'directory.entra_tested':
			return m.journal_directory_entra_tested({ actor }, o);
		case 'directory.entra_secret_set':
			return m.journal_directory_entra_secret_set({ actor }, o);
		case 'directory.entra_secret_cleared':
			return m.journal_directory_entra_secret_cleared({ actor }, o);
		case 'directory.entra_secret_expiring':
			// target is the day the secret expires (YYYY-MM-DD).
			return d.reason === 'expired'
				? m.journal_directory_entra_secret_expired(
						{ date: entraDay(text(d.target), locale) },
						o
					)
				: m.journal_directory_entra_secret_expiring(
						{ date: entraDay(text(d.target), locale) },
						o
					);
		case 'directory.password_rule':
			return m.journal_directory_password_rule({}, o) + change();
		case 'directory.rights_imported':
			// One event for the space, then one per folder changed (its path
			// as the target), as the server writes them.
			// A locked folder says so, with its reason (the preview's words).
			return d.kind === 'locked'
				? m.journal_directory_rights_locked(
						{ actor, target, reason: lockedReason(text(d.reason), locale) },
						o
					)
				: m.journal_directory_rights_imported({ actor, target }, o);

		case 'upload.refused': {
			// In a personal space, the extension only: never the file's name.
			const kind = text(d.kind);
			const file =
				text(d.name) ||
				('kind' in d
					? kind
						? m.journal_upload_file_kind({ kind }, o)
						: m.journal_upload_file_no_kind({}, o)
					: '');
			const name =
				typeof d.bytes === 'number' ? `${file} (${formatBytes(d.bytes, locale)})` : file;
			if (!file.trim()) return generic();
			switch (d.reason) {
				case 'quota':
					return m.journal_upload_refused_quota({ actor, name }, o);
				case 'file_type':
					return m.journal_upload_refused_file_type({ actor, name }, o);
				default:
					return m.journal_upload_refused({ actor, name }, o);
			}
		}

		case 'backup.download':
		case 'backup.folder':
		case 'backup.schedule':
		case 'backup.offsite_settings':
		case 'backup.offsite_copy':
		case 'backup.archive_download':
		case 'backup.restore':
			return describeBackupEvent(event, actor, locale) ?? generic();

		default:
			return generic();
	}
}
