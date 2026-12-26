import { error } from '@sveltejs/kit';
import * as m from '#lib/paraglide/messages.js';

/*
 * The tabs of Administration, in their order, listed once (issue #271).
 * The layout (routes/(app)/admin/+layout.svelte) shows the tabs whose
 * `shown` is true; the page of a hidden tab answers 404 (`adminTabGuard`
 * in its +page.ts), so that the pages of v0.6 can be merged empty and
 * turned on, each by its issue, by changing its own `shown` line:
 *  - overview: #278;
 *  - groups and spaces: #272;
 *  - quotas: #274;
 *  - security: #275 (password rules) and #276 (everyone's API tokens), two
 *    panels in their own files (components/admin/security/); only #275
 *    turns the tab on;
 *  - journal: #277.
 * Each entry spans several lines so that two issues turning on two tabs
 * never touch neighbouring lines; tabs.test.ts has one test per tab, for the
 * same reason.
 *
 * Hiding a tab is a comfort of display, never a protection: every route a
 * tab calls refuses by itself on the server (`requireAdmin` under /admin).
 */

export const ADMIN_TABS = [
	{
		id: 'overview',
		route: '/(app)/admin/overview',
		href: '/admin/overview',
		label: m.admin_tab_overview,
		shown: true
	},
	{
		id: 'users',
		route: '/(app)/admin/users',
		href: '/admin/users',
		label: m.admin_tab_users,
		shown: true
	},
	{
		id: 'groups',
		route: '/(app)/admin/groups',
		href: '/admin/groups',
		label: m.admin_tab_groups,
		shown: true
	},
	{
		id: 'spaces',
		route: '/(app)/admin/spaces',
		href: '/admin/spaces',
		label: m.admin_tab_spaces,
		shown: true
	},
	{
		id: 'quotas',
		route: '/(app)/admin/quotas',
		href: '/admin/quotas',
		label: m.admin_tab_quotas,
		shown: true
	},
	{
		id: 'security',
		route: '/(app)/admin/security',
		href: '/admin/security',
		label: m.admin_tab_security,
		shown: true
	},
	{
		id: 'storage',
		route: '/(app)/admin/storage',
		href: '/admin/storage',
		label: m.admin_tab_storage,
		shown: true
	},
	{
		id: 'components',
		route: '/(app)/admin/components',
		href: '/admin/components',
		label: m.admin_tab_components,
		shown: true
	},
	{
		id: 'journal',
		route: '/(app)/admin/journal',
		href: '/admin/journal',
		label: m.admin_tab_journal,
		shown: true
	},
	{
		id: 'backup',
		route: '/(app)/admin/backup',
		href: '/admin/backup',
		label: m.admin_tab_backup,
		shown: true
	},
	{
		id: 'about',
		route: '/(app)/admin/about',
		href: '/admin/about',
		label: m.admin_tab_about,
		shown: true
	}
] as const;

export type AdminTabId = (typeof ADMIN_TABS)[number]['id'];

/** The tabs the layout shows, in order. */
export function shownAdminTabs() {
	return ADMIN_TABS.filter((tab) => tab.shown);
}

/** Whether the tab `id` is shown. */
export function adminTabShown(id: AdminTabId): boolean {
	return ADMIN_TABS.some((tab) => tab.id === id && tab.shown);
}

/** For a tab's +page.ts: a hidden tab's page is not found. */
export function adminTabGuard(id: AdminTabId): void {
	if (!adminTabShown(id)) error(404, 'Not found');
}

/** The tab of `href` is the current one: its page, or a page under it (/admin/components/entra). */
export function tabCurrent(pathname: string, href: string): boolean {
	return pathname === href || pathname.startsWith(href + '/');
}

/** The id of the component whose page is open (/admin/components/<id>), null on any other page. */
export function componentPageId(pathname: string): string | null {
	const match = /^\/admin\/components\/([^/]+)\/?$/.exec(pathname);
	return match ? decodeURIComponent(match[1]) : null;
}
