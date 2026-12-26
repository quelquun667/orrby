<script lang="ts">
	import { toast } from 'svelte-sonner';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import { spaces } from '#lib/files/spaces.svelte.ts';
	import { watchUploads } from '#lib/files/usage.ts';
	import { err_drop_folder } from '#lib/paraglide/messages.js';
	import { uploadQueue } from '#lib/upload/index.ts';

	/*
	 * What the uploads bring to the screen, kept apart from the shell so the
	 * upload queue is not part of the first screen: it is fetched with the
	 * other parts that wait for the page to be drawn (see Deferred).
	 */

	// Something new arrived in a folder: show it if that folder is on screen, and look at the
	// bytes used again (the storage gauge). A burst of finished files makes one of each.
	$effect(() => watchUploads(uploadQueue, explorer, spaces));

	// A dropped folder with no file in it has no row in the panel to carry its failure.
	$effect(() => uploadQueue.onFolderFailed(() => toast.error(err_drop_folder())));
</script>
