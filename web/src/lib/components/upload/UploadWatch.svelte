<script lang="ts">
	import { holdUploadWatch } from '#lib/files/upload-watch.ts';

	/*
	 * What the uploads bring to the screen, kept apart from the shell so the
	 * upload queue is not part of the first screen: it is fetched with the
	 * other parts that wait for the page to be drawn (see Deferred). A gesture
	 * that fetched `actions.ts` first has already plugged the same listeners:
	 * they are shared, never plugged twice.
	 */
	$effect(() => holdUploadWatch());
</script>
