import type { AdminSettings, UpdateAdminSettingsRequest } from '#lib/api/types.ts';

/*
 * The pending change of the administration settings, as pure functions: the
 * switches as the person left them, against what the server holds. Nothing
 * here calls the API; the page sends `settingsPatch` on "Save".
 */

/** The settings as they must be sent: only what differs from the saved ones. */
export function settingsPatch(
	saved: AdminSettings,
	draft: AdminSettings
): UpdateAdminSettingsRequest {
	const patch: UpdateAdminSettingsRequest = {};
	if (draft.homeDiskForQuotaUsers !== saved.homeDiskForQuotaUsers) {
		patch.homeDiskForQuotaUsers = draft.homeDiskForQuotaUsers;
	}
	return patch;
}

/** How many settings differ: each counts as one change in the "Save" bar. */
export function countSettingChanges(saved: AdminSettings | null, draft: AdminSettings): number {
	return saved ? Object.keys(settingsPatch(saved, draft)).length : 0;
}
