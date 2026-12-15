import { API_BASE, reportAddonNotFound } from '#lib/api/client.ts';
import {
	addon_calendar_menu,
	addon_calendar_name,
	addon_notes_menu,
	addon_notes_name,
	addon_reminders_menu,
	addon_reminders_name,
	calendar_linkaction_label,
	notes_linkaction_label,
	reminders_badge,
	reminders_linkaction_label
} from '#lib/paraglide/messages.js';
import type { AddonFrontend } from './registry.ts';

/*
 * The one hand-written list of the addons that have screens or actions in
 * the web app, as `internal/addons/all/all.go` is for the server. An addon
 * the server compiles in but this list does not know has no screen: its
 * `/a/<id>` page is the 404 page and its menu entries are not shown.
 *
 * To bring an addon's front end (its screens live in `web/src/lib/addons/<id>/`):
 *
 *   - add its entry here: `screen` is a dynamic `import()` of its root
 *     component, so nothing of it is loaded until the page opens;
 *   - `menuLabels` maps each `labelKey` of the menu entries the server sends
 *     (`GET /auth/me`) to its message function (`m.addon_<id>_menu`): a static
 *     import of that one message, never a lookup by name, so the opening
 *     does not carry every message of the app;
 *   - `screen` is optional: the version history has none (its screens are in
 *     the explorer), only `settings`, a dynamic `import()` of the form shown
 *     under its card on Administration > Components;
 *   - `linkActions` ("+ Link" on a file), `searchGroupLabel` (the heading of
 *     its group in the Ctrl+K palette) and `commands` (palette commands) are
 *     optional.
 *
 * Keep this file small and its imports static and light: it is part of the
 * opening (see "The JavaScript budget" in CONTRIBUTING.md).
 */
export const FRONTENDS: readonly AddonFrontend[] = [
	{
		id: 'notes',
		// The screens are their own chunk: nothing of Notes loads before `/a/notes` opens.
		screen: () => import('./notes/NotesScreen.svelte'),
		menuLabels: { addon_notes_menu },
		// The heading of its results in the Ctrl+K palette.
		searchGroupLabel: addon_notes_name,
		// Its notes linked to a file show under "Notes (n)" in the details panel.
		linkGroupLabel: addon_notes_name,
		// "+ Link" > "Link a note": the dialog is its own code, loaded when chosen.
		linkActions: [
			{
				id: 'link-note',
				label: notes_linkaction_label,
				run: async (target) => {
					const { openLinkNoteDialog } = await import('./notes/link-note.ts');
					await openLinkNoteDialog(target);
				}
			}
		]
	},
	{
		id: 'ntfsimport',
		// No page nor menu entry: the import is under its card on
		// Administration > Components, in its own chunk.
		menuLabels: {},
		settings: () => import('./ntfsimport/NtfsImportPanel.svelte')
	},
	{
		id: 'history',
		// No page of its own, no menu entry: the screens are in the explorer.
		menuLabels: {},
		// The form is its own chunk, loaded when the Components page shows the added card.
		settings: () => import('#lib/components/admin/HistorySettingsForm.svelte')
	},
	{
		id: 'reminders',
		// The screens are their own chunk: nothing of Reminders loads before `/a/reminders` opens.
		screen: () => import('./reminders/RemindersScreen.svelte'),
		menuLabels: { addon_reminders_menu },
		searchGroupLabel: addon_reminders_name,
		linkGroupLabel: addon_reminders_name,
		linkActions: [
			{
				id: 'link-reminder',
				label: reminders_linkaction_label,
				run: async (target) => {
					const { openLinkReminderDialog } = await import('./reminders/link-reminder.ts');
					await openLinkReminderDialog(target);
				}
			}
		],
		// The overdue reminders, on the sidebar entry: one small request.
		badge: {
			load: async () => {
				const response = await fetch(`${API_BASE}/addons/reminders/summary`, {
					credentials: 'same-origin'
				});
				if (!response.ok) {
					// A 404 `addon_not_found` means the component left or was closed to
					// this account: tell the session, so the open page leaves (#78).
					if (response.status === 404) {
						const body = (await response.json().catch(() => null)) as {
							error?: { code?: string };
						} | null;
						reportAddonNotFound(404, body?.error?.code ?? '', response.url);
					}
					throw new Error(String(response.status));
				}
				return ((await response.json()) as { overdue: number }).overdue;
			},
			label: (count) => reminders_badge({ count })
		}
	},
	{
		id: 'calendar',
		// The screens are their own chunk: nothing of Calendar loads before `/a/calendar` opens.
		screen: () => import('./calendar/CalendarScreen.svelte'),
		menuLabels: { addon_calendar_menu },
		searchGroupLabel: addon_calendar_name,
		// Its events linked to a file show under "Calendar (n)" in the details panel.
		linkGroupLabel: addon_calendar_name,
		// "+ Link" > "Link an event": the dialog is its own code, loaded when chosen.
		linkActions: [
			{
				id: 'link-event',
				label: calendar_linkaction_label,
				run: async (target) => {
					const { openLinkEventDialog } = await import('./calendar/link-event.ts');
					await openLinkEventDialog(target);
				}
			}
		]
	},
	{
		id: 'ldap',
		// No page of its own: the settings form and the "To link" page (routes/(app)/admin/directory) are its screens.
		menuLabels: {},
		// The form is its own chunk, loaded when the Components page shows the added card.
		settings: () => import('#lib/components/admin/DirectorySettingsForm.svelte')
	},
	{
		id: 'sso',
		menuLabels: {},
		settings: () => import('#lib/components/admin/DirectorySettingsForm.svelte')
	},
	{
		id: 'entra',
		// No page of its own: the settings form, the "To link" page and the banner of the administration are its screens.
		menuLabels: {},
		// A form of its own (groups, secret, test), loaded when the Components page shows the added card.
		settings: () => import('#lib/components/admin/EntraSettingsForm.svelte')
	},
	{
		id: 'devices',
		// No page of its own, no sidebar entry: a button in the top bar, a part that
		// lives on every page, and "Send to..." in the menu of a file (explorer, menu.ts).
		menuLabels: {},
		// Each is its own chunk: nothing of Devices loads before the component is added.
		topBar: () => import('./devices/DevicesButton.svelte'),
		host: () => import('./devices/DevicesHost.svelte')
	}
];
