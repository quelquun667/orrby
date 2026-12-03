<script lang="ts">
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import type { FileEntry } from '#lib/files/model.ts';
	import { MAX_SVG_BYTES } from '#lib/preview/text.ts';
	import Fallback from './Fallback.svelte';
	import ImageView from './ImageView.svelte';

	/*
	 * An SVG is shown as a picture, never put in the page: the <img> points at
	 * GET /nodes/{id}/content?as=svg, which the server answers as image/svg+xml
	 * under `sandbox; default-src 'none'`. A script in it cannot run, not even
	 * if the link is opened in a tab of its own (a blob: URL would be a document
	 * of Orrby's origin there). One too big for that is not shown.
	 */
	let { entry, onswipe }: { entry: FileEntry; onswipe: (side: 'previous' | 'next') => void } =
		$props();

	let failed = $state(false);
	let attempt = $state(0);

	const tooBig = $derived(entry.bytes > MAX_SVG_BYTES);
	const src = $derived(explorer.api.contentUrl(entry.id, 'svg'));

	$effect(() => {
		void entry.id;
		failed = false;
	});
</script>

{#if failed || tooBig}
	<Fallback
		{entry}
		{failed}
		onretry={() => {
			failed = false;
			attempt++;
		}}
	/>
{:else}
	{#key attempt}
		<ImageView {src} alt={entry.name} {onswipe} onfail={() => (failed = true)} />
	{/key}
{/if}
