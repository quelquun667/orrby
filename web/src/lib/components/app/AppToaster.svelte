<script lang="ts">
	import { Toaster } from '#lib/components/ui/sonner/index.ts';
	import { pending, toastOffsets } from '#lib/forms/pending.svelte.ts';

	/*
	 * The toast stack of the whole app. Loaded by Deferred once the first
	 * screen is drawn: the toasts raised before that wait in svelte-sonner's
	 * store and show as soon as this is mounted.
	 */

	// Above the save bar while it shows, so that a toast never covers Cancel and Save.
	const offsets = $derived(toastOffsets(pending.barRoom));
</script>

<Toaster offset={offsets.offset} mobileOffset={offsets.mobileOffset} />
