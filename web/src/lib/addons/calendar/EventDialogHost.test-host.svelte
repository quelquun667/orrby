<script lang="ts">
	import EventDialog from './EventDialog.svelte';
	import type { CalendarFiles } from './files-port.ts';
	import { STUB_CALENDAR } from './mock.ts';
	import type { CalendarApi, CalendarInfo } from './types';
	import type { DialogTarget } from './view.ts';

	/* The event box with the button that opens it, as the screen has it. */
	let {
		api,
		files,
		target,
		now,
		calendars = [STUB_CALENDAR]
	}: {
		api: CalendarApi;
		files: CalendarFiles;
		target: DialogTarget;
		now: () => Date;
		calendars?: CalendarInfo[];
	} = $props();

	let open = $state(false);
</script>

<button id="opener" type="button" onclick={() => (open = true)}>Open</button>
<EventDialog bind:open {target} {api} {files} {now} {calendars} onchanged={() => {}} />
