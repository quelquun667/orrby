<script lang="ts">
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import type { FileEntry } from '#lib/files/model.ts';
	import { cn } from '#lib/utils.ts';
	import FileIcon from './FileIcon.svelte';

	/*
	 * The top of a tile of the grid: the file's type icon, and over it the
	 * 256 px thumbnail once the server has one. The tile has its height from
	 * the start, so nothing moves when the picture arrives; the picture has a
	 * plain background, so the icon does not show through a transparent PNG; a thumbnail that
	 * is pending or that fails to load leaves the icon.
	 */
	let { entry, class: className }: { entry: FileEntry; class?: string } = $props();

	let loaded = $state(false);
	let failed = $state(false);

	const url = $derived(
		entry.thumbnail === 'ready' ? explorer.api.thumbnailUrl(entry.id, 256) : null
	);

	$effect(() => {
		// Another thumbnail in the same tile (a row reused for another file).
		void url;
		loaded = false;
		failed = false;
	});
</script>

<span class={cn('relative block overflow-hidden', className)}>
	<FileIcon kind={entry.kind} class="size-full rounded-none" iconClass="size-8" />
	{#if url && !failed}
		<img
			src={url}
			alt=""
			loading="lazy"
			decoding="async"
			draggable="false"
			onload={() => (loaded = true)}
			onerror={() => (failed = true)}
			class={cn(
				'absolute inset-0 size-full opacity-0 transition-opacity duration-(--duration-base) ease-out data-[loaded=true]:opacity-100 motion-reduce:transition-none',
				// A 3D thumbnail is a square drawn on --muted with its own margin: the whole model, not a crop.
				entry.kind === 'model' ? 'bg-muted object-contain' : 'bg-card object-cover'
			)}
			data-loaded={loaded}
		/>
	{/if}
</span>
