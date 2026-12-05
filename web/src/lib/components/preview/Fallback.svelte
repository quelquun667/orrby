<script lang="ts">
	import DownloadIcon from '@lucide/svelte/icons/download';
	import RefreshIcon from '@lucide/svelte/icons/refresh-cw';
	import FileIcon from '#lib/components/app/FileIcon.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import type { FileEntry } from '#lib/files/model.ts';
	import {
		action_download,
		action_retry,
		details_thumbnail_alt,
		viewer_load_failed,
		viewer_unavailable,
		viewer_unavailable_hint
	} from '#lib/paraglide/messages.js';

	/*
	 * What the viewer shows when it has nothing to show: a type it cannot read
	 * ("unavailable", with the download), or a file that failed to load (with
	 * a retry). The file name stays in the bar above. A video the browser
	 * cannot play (MOV, MKV) shows its poster there, in the biggest size, once
	 * the Video previews addon made one; an image that failed, its thumbnail.
	 */
	let {
		entry,
		failed = false,
		onretry
	}: { entry: FileEntry; failed?: boolean; onretry?: () => void } = $props();

	// No request for a file without a thumbnail: the link exists only when it is ready.
	const thumbUrl = $derived(
		(entry.kind === 'image' || entry.kind === 'video' || entry.kind === 'model') &&
			entry.thumbnail === 'ready'
			? explorer.api.thumbnailUrl(entry.id, 1024)
			: null
	);
	let thumbLoaded = $state(false);
	let thumbFailed = $state(false);
	const showThumb = $derived(thumbUrl !== null && !thumbFailed);
</script>

<div class="grid size-full place-items-center p-6">
	<div
		class={[
			'flex w-full flex-col items-center gap-4 rounded-xl bg-card p-8 text-center text-card-foreground shadow-overlay',
			showThumb ? 'max-w-xl' : 'max-w-sm'
		]}
	>
		{#if thumbUrl && showThumb}
			<img
				src={thumbUrl}
				alt={thumbLoaded ? details_thumbnail_alt({ name: entry.name }) : ''}
				decoding="async"
				draggable="false"
				onload={() => (thumbLoaded = true)}
				onerror={() => (thumbFailed = true)}
				class="max-h-[50vh] w-full rounded-lg bg-muted object-contain"
				data-testid="fallback-thumbnail"
			/>
		{:else}
			<FileIcon kind={entry.kind} class="rounded-2xl size-20" iconClass="size-9" />
		{/if}
		<div class="flex flex-col gap-1.5">
			<h2 class="text-lg font-bold">
				{failed ? viewer_load_failed() : viewer_unavailable()}
			</h2>
			<p class="text-muted-foreground">
				{entry.format ? `${entry.format} · ` : ''}{viewer_unavailable_hint()}
			</p>
		</div>
		<div class="flex flex-wrap justify-center gap-2">
			{#if failed && onretry}
				<Button variant="secondary" onclick={onretry}>
					<RefreshIcon aria-hidden="true" />
					{action_retry()}
				</Button>
			{/if}
			<Button href={explorer.api.downloadUrl(entry.id)} download>
				<DownloadIcon aria-hidden="true" />
				{action_download()}
			</Button>
		</div>
	</div>
</div>
