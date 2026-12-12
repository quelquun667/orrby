<script lang="ts">
	import CollectionsColumn, { type ColumnOps } from '../shared/CollectionsColumn.svelte';
	import { listErrorText } from './errors.ts';
	import type { ListColour, ReminderListInfo, RemindersApi } from './types';

	/*
	 * The column of lists of the Reminders screen: "My lists" and "Shared with
	 * me", with the menu of each. It is the generic column
	 * (../shared/CollectionsColumn.svelte) wired to the Reminders API.
	 */
	let {
		items,
		api,
		selected = null,
		onselect,
		onreload
	}: {
		items: ReminderListInfo[];
		api: RemindersApi;
		/** The list the screen shows alone; null: every list shown. */
		selected?: string | null;
		onselect?: (id: string | null) => void;
		/** Something changed: the screen reads the lists and the reminders again. */
		onreload: () => void;
	} = $props();

	const ops: ColumnOps = {
		create: (name) => api.createList({ name }),
		rename: (id, name) => api.updateList(id, { name }),
		colour: (id, colour) => api.updateList(id, { colour: colour as ListColour }),
		view: (id, input) =>
			api.setListView(id, input as { hidden?: boolean; colour?: ListColour | null }),
		remove: (id) => api.deleteList(id),
		exportFile: (id) => api.exportList(id),
		shareOps: (id) => ({
			load: () => api.listShares(id),
			save: (request) => api.setListShares(id, request),
			preview: (user, group) => api.previewListShares(id, user, group)
		})
	};
</script>

<CollectionsColumn
	kind="list"
	{items}
	{ops}
	errorText={listErrorText}
	{onreload}
	{selected}
	{onselect}
/>
