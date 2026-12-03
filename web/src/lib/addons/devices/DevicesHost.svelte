<script lang="ts">
	import { untrack } from 'svelte';
	import DevicesDialog from './DevicesDialog.svelte';
	import ReceivedPanel from './ReceivedPanel.svelte';
	import SaveToDialog from './SaveToDialog.svelte';
	import { devices } from './shared.svelte.ts';
	import type { DevicesStore } from './store.svelte.ts';

	/*
	 * The part of Devices that lives on every page while the component is
	 * added: it registers this browser and opens its socket (and closes it
	 * when it is unmounted, which is what removing the component does), and
	 * holds the dialogs and the notification of a received file.
	 */
	let { store = devices }: { store?: DevicesStore } = $props();

	// `start` and `stop` read what they write: they run outside the effect's own reads.
	$effect(() => {
		untrack(() => store.start());
		return () => untrack(() => store.stop());
	});
</script>

<ReceivedPanel {store} />
<DevicesDialog {store} />
<SaveToDialog {store} />
