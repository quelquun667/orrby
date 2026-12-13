<script lang="ts">
	import CollectionsColumn, { type ColumnOps } from '../shared/CollectionsColumn.svelte';
	import { calendarErrorText } from './errors.ts';
	import type { CalendarApi, CalendarInfo, Colour } from './types';

	/*
	 * The column of calendars of the Calendar screen: "My calendars" and "Shared
	 * with me", with the menu of each. It is the generic column
	 * (../shared/CollectionsColumn.svelte) wired to the Calendar API.
	 */
	let {
		items,
		api,
		onreload
	}: {
		items: CalendarInfo[];
		api: CalendarApi;
		/** Something changed: the screen reads the calendars and the events again. */
		onreload: () => void;
	} = $props();

	const ops: ColumnOps = {
		create: (name) => api.createCalendar({ name }),
		rename: (id, name) => api.updateCalendar(id, { name }),
		colour: (id, colour) => api.updateCalendar(id, { colour: colour as Colour }),
		view: (id, input) =>
			api.setCalendarView(id, input as { hidden?: boolean; colour?: Colour | null }),
		remove: (id) => api.deleteCalendar(id),
		exportFile: (id) => api.exportCalendar(id),
		shareOps: (id) => ({
			load: () => api.calendarShares(id),
			save: (request) => api.setCalendarShares(id, request),
			preview: (user, group) => api.previewCalendarShares(id, user, group)
		})
	};
</script>

<CollectionsColumn kind="calendar" {items} {ops} errorText={calendarErrorText} {onreload} />
