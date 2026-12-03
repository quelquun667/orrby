import type {
	LinkCreationDefault,
	LinkPermission,
	LinkPermissionSetting,
	User
} from '#lib/api/types.ts';

/*
 * The permission "Create links" as the Users page shows it before "Save": the
 * answer the server will give once the pending settings are applied. The
 * server decides (`sharing.CreateLinkPermission`); this mirrors its order for
 * the preview only: an administrator, the person's own setting, their groups
 * (none before v0.6), the server's default.
 */
export function previewPermission(
	isAdmin: boolean,
	setting: LinkPermissionSetting,
	serverDefault: LinkCreationDefault
): LinkPermission {
	if (isAdmin) return { setting, effective: true, source: 'admin' };
	if (setting !== 'default') return { setting, effective: setting === 'allowed', source: 'own' };
	return { setting, effective: serverDefault === 'everyone', source: 'default' };
}

/** The setting a person has now, `default` when the server sent none. */
export const settingOf = (user: User): LinkPermissionSetting =>
	user.linkPermission?.setting ?? 'default';
