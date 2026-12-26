import type { AdminAddon } from '#lib/api/types.ts';
import { canErase, isAdded, showsAccess, type CardStatus } from './model.ts';

/*
 * The sections of the page of a component (Administration > Components >
 * <name>), in the order the page shows them; the shortcuts above them link
 * only to those that exist. Their ids are the anchors (`#reglages`). The
 * settings form renders "Settings", "Test" and "Sync" as sibling cards; the
 * page renders "Add", "Who can use it" and "Remove".
 */

export type SectionId = 'ajouter' | 'reglages' | 'test' | 'synchronisation' | 'acces' | 'retirer';

/** The message key of each section's title. */
export const SECTION_KEY: Readonly<Record<SectionId, string>> = {
	ajouter: 'addon_page_section_add',
	reglages: 'addon_page_section_settings',
	test: 'addon_page_section_test',
	synchronisation: 'addon_page_section_sync',
	acces: 'addon_page_section_access',
	retirer: 'addon_page_section_remove'
};

/** The components whose settings form has a "Test" card. */
export const TEST_IDS: readonly string[] = ['sso', 'entra', 'ldap'];
/** The components whose settings form has a "Sync" card. */
export const SYNC_IDS: readonly string[] = ['entra', 'ldap'];

/**
 * The sections of a component's page. `hasForm`: the web app has a settings
 * form (or panel) for it (`settingsFormFor`). Not added: "Add", then "Who
 * can use it" once the add is chosen (people only), then "Remove" for the
 * data kept of a removed one (its erase). Added: "Settings" while it runs
 * (the form, or "has no settings"), "Test" and "Sync" when its form has
 * them, "Who can use it" (people only), "Remove". A removal chosen hides
 * the settings, as the card does today.
 */
export function sectionsOf(addon: AdminAddon, status: CardStatus, hasForm: boolean): SectionId[] {
	const out: SectionId[] = [];
	if (!isAdded(addon)) {
		out.push('ajouter');
		if (showsAccess(addon, status)) out.push('acces');
		if (canErase(addon)) out.push('retirer');
		return out;
	}
	if (addon.state === 'added' && (status === 'running' || status === 'will_configure')) {
		out.push('reglages');
		if (hasForm && TEST_IDS.includes(addon.id)) out.push('test');
		if (hasForm && SYNC_IDS.includes(addon.id)) out.push('synchronisation');
	}
	if (showsAccess(addon, status)) out.push('acces');
	out.push('retirer');
	return out;
}
