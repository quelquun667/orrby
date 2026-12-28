<script lang="ts">
	import DownloadIcon from '@lucide/svelte/icons/download';
	import MoveIcon from '@lucide/svelte/icons/folder-input';
	import EyeIcon from '@lucide/svelte/icons/eye';
	import LinkIcon from '@lucide/svelte/icons/link';
	import PencilIcon from '@lucide/svelte/icons/pencil';
	import PlayIcon from '@lucide/svelte/icons/play';
	import StarIcon from '@lucide/svelte/icons/star';
	import StarOffIcon from '@lucide/svelte/icons/star-off';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { startRename } from '#lib/files/actions-gate.ts';
	import {
		openEntry,
		showInFolder,
		startMove,
		toggleFavorite,
		trash
	} from '#lib/files/quick-actions.ts';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import { canShare, startShare } from '#lib/sharing/state.svelte.ts';
	import { exactDate, placeLabel, sizeLabel, typeLabel } from '#lib/files/labels.ts';
	import type { FileEntry } from '#lib/files/model.ts';
	import { durationLabel, videoMedia } from '#lib/addons/videopreviews/client.ts';
	import { versionsAvailable } from '#lib/history/availability.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import {
		action_open,
		action_trash,
		action_download,
		action_move_to,
		action_rename,
		col_modified,
		col_size,
		details_contents,
		details_created,
		details_duration,
		details_location,
		details_thumbnail_alt,
		favorites_add,
		favorites_remove,
		favorites_show_in_folder,
		items_count,
		nav_my_files,
		share_action
	} from '#lib/paraglide/messages.js';
	import FileIcon from './FileIcon.svelte';
	import LinkedItems from './LinkedItems.svelte';

	/*
	 * What the details panel (desktop) and the bottom sheet (phone) both show:
	 * a thumbnail block, the name and type, the properties and the actions.
	 * An image whose thumbnail is ready shows it (the biggest size the server
	 * makes); every other file, and an image whose thumbnail is pending or does
	 * not load, shows a drawing with the colour tokens.
	 */
	let {
		entry,
		headingId,
		sheet = false
	}: { entry: FileEntry; headingId: string; sheet?: boolean } = $props();

	// In a collection, the entry's own place; in a folder, the folder on screen.
	const place = $derived(explorer.places[entry.id]);
	const location = $derived(
		place
			? placeLabel(place, nav_my_files())
			: [explorer.rootLabel, ...explorer.path.map((p) => p.name)].join(' / ')
	);
	const downloadHref = $derived(
		entry.kind === 'folder' ? null : explorer.api.downloadUrl(entry.id)
	);
	const generic = $derived(['folder', 'code', 'sheet', 'archive', 'model'].includes(entry.kind));

	// No request for a file without a thumbnail: the link exists only when it is ready.
	const thumbUrl = $derived(
		(entry.kind === 'image' || entry.kind === 'video' || entry.kind === 'model') &&
			entry.thumbnail === 'ready'
			? explorer.api.thumbnailUrl(entry.id, 1024)
			: null
	);
	let thumbLoaded = $state(false);
	let thumbFailed = $state(false);

	$effect(() => {
		// Another file in the same block: its picture starts again.
		void thumbUrl;
		thumbLoaded = false;
		thumbFailed = false;
	});

	// The versions of a file, from the History component once it is added: its own chunk, fetched when a file is picked.
	const versionsOn = $derived(
		entry.kind !== 'folder' &&
			explorer.collection !== 'recent' &&
			versionsAvailable(
				session.addons,
				explorer.spaces.list.find((space) => space.id === entry.spaceId)
			)
	);

	// The duration of a video, from the Video previews addon once it is added.
	const videoAddon = $derived(session.addons.some((a) => a.id === 'videopreviews'));
	let duration = $state<number | null>(null);
	$effect(() => {
		const id = entry.id;
		duration = null;
		if (entry.kind !== 'video' || !videoAddon) return;
		let live = true;
		void videoMedia(id).then((media) => {
			if (live) duration = media?.durationSeconds ?? null;
		});
		return () => {
			live = false;
		};
	});
</script>

<div class="flex flex-col gap-3.5">
	<div
		class="relative grid place-items-center overflow-hidden rounded-lg bg-secondary {sheet
			? 'h-38'
			: 'h-50'}"
	>
		<div class="contents" aria-hidden="true">
			{#if entry.kind === 'pdf' || entry.kind === 'doc'}
				<div
					class="flex h-39 w-29 flex-col gap-1.5 rounded-sm bg-white px-3 py-3.5 shadow-raised max-md:h-31 max-md:w-23"
				>
					<span class="block h-1.5 w-3/5 rounded-xs bg-border-strong"></span>
					<span class="block h-1 rounded-xs bg-border"></span>
					<span class="block h-1 w-3/4 rounded-xs bg-border"></span>
					<span class="my-1 block h-9 rounded-xs bg-primary-soft"></span>
					<span class="block h-1 rounded-xs bg-border"></span>
					<span class="block h-1 rounded-xs bg-border"></span>
					<span class="block h-1 w-3/4 rounded-xs bg-border"></span>
				</div>
			{:else if entry.kind === 'image'}
				<div class="absolute inset-0 bg-linear-to-b from-file-image-soft to-primary-soft">
					<span class="absolute top-[26%] left-[62%] size-8 rounded-full bg-warning-soft"
					></span>
					<span
						class="absolute -bottom-[36%] -left-[10%] size-[80%] rounded-full bg-file-image opacity-70"
					></span>
					<span
						class="absolute -bottom-[48%] left-[34%] size-[90%] rounded-full bg-file-image"
					></span>
				</div>
			{:else if entry.kind === 'video'}
				<div class="absolute inset-0 grid place-items-center bg-file-video-soft">
					<span
						class="grid size-14 place-items-center rounded-full bg-file-video text-white"
					>
						<PlayIcon class="ms-0.5 size-5 fill-current" />
					</span>
				</div>
			{:else if generic}
				<FileIcon
					kind={entry.kind}
					class="size-26 rounded-xl max-md:size-21"
					iconClass="size-12 max-md:size-10"
				/>
			{/if}
		</div>
		{#if thumbUrl && !thumbFailed}
			<img
				src={thumbUrl}
				alt={thumbLoaded ? details_thumbnail_alt({ name: entry.name }) : ''}
				decoding="async"
				draggable="false"
				onload={() => (thumbLoaded = true)}
				onerror={() => (thumbFailed = true)}
				class="absolute inset-0 size-full bg-card object-contain opacity-0 transition-opacity duration-(--duration-base) ease-out data-[loaded=true]:opacity-100 motion-reduce:transition-none"
				data-testid="details-thumbnail"
				data-loaded={thumbLoaded}
			/>
		{/if}
	</div>

	<h2 id={headingId} class="mt-0.5 text-lg font-bold break-all">{entry.name}</h2>
	<p class="-mt-2.5 text-muted-foreground">{typeLabel(entry)}</p>

	<dl class="flex flex-col gap-2.5 border-y py-3.5">
		<div class="flex justify-between gap-3">
			<dt class="text-muted-foreground">
				{entry.kind === 'folder' ? details_contents() : col_size()}
			</dt>
			<dd class="text-end font-medium">
				{entry.kind === 'folder'
					? items_count({ count: entry.itemCount ?? 0 })
					: sizeLabel(entry)}
			</dd>
		</div>
		{#if duration !== null}
			<div class="flex justify-between gap-3" data-testid="details-duration">
				<dt class="text-muted-foreground">{details_duration()}</dt>
				<dd class="text-end font-medium tabular-nums">{durationLabel(duration)}</dd>
			</div>
		{/if}
		<div class="flex justify-between gap-3">
			<dt class="text-muted-foreground">{col_modified()}</dt>
			<dd class="text-end font-medium">{exactDate(entry.modifiedAt)}</dd>
		</div>
		<div class="flex justify-between gap-3">
			<dt class="text-muted-foreground">{details_created()}</dt>
			<dd class="text-end font-medium">{exactDate(entry.createdAt)}</dd>
		</div>
		<div class="flex justify-between gap-3">
			<dt class="text-muted-foreground">{details_location()}</dt>
			<dd class="text-end font-medium">{location}</dd>
		</div>
	</dl>

	<LinkedItems {entry} />

	{#if versionsOn}
		{#await import('#lib/history/VersionsSection.svelte') then { default: Versions }}
			<Versions {entry} canRestore={explorer.mayChange} />
		{/await}
	{/if}

	{#if sheet}
		<div class="grid grid-cols-2 gap-2">
			{@render actions('h-12 gap-2 px-2')}
		</div>
	{:else}
		<div class="flex flex-col gap-2">
			{#if downloadHref}
				<Button class="w-full" onclick={() => openEntry(entry)}>
					<EyeIcon aria-hidden="true" />
					{action_open()}
				</Button>
				<Button variant="secondary" class="w-full" href={downloadHref} download>
					<DownloadIcon aria-hidden="true" />
					{action_download()}
				</Button>
			{/if}
			<div class="grid grid-cols-2 gap-2">
				{@render star('')}
				{#if place}
					<Button variant="secondary" onclick={() => showInFolder(entry)}>
						{favorites_show_in_folder()}
					</Button>
				{/if}
			</div>
			{#if explorer.mayChange}
				<div class="grid grid-cols-2 gap-2">
					<Button variant="secondary" onclick={() => startRename(entry.id)}>
						<PencilIcon aria-hidden="true" />
						{action_rename()}
					</Button>
					<Button variant="secondary" onclick={() => startMove(entry.id)}>
						<MoveIcon aria-hidden="true" />
						{action_move_to()}
					</Button>
				</div>
				{#if canShare()}
					<Button variant="secondary" class="w-full" onclick={() => startShare(entry)}>
						<LinkIcon aria-hidden="true" />
						{share_action()}
					</Button>
				{/if}
				<Button
					variant="secondary"
					class="w-full text-destructive"
					onclick={() => void trash(entry.id)}
				>
					<Trash2Icon aria-hidden="true" />
					{action_trash()}
				</Button>
			{/if}
		</div>
	{/if}
</div>

{#snippet star(cls: string)}
	<Button
		variant="secondary"
		class={cls || 'h-auto min-h-9 py-1.5 whitespace-normal'}
		aria-pressed={entry.starred === true}
		onclick={() => void toggleFavorite([entry])}
	>
		{#if entry.starred}
			<StarOffIcon class={cls ? 'size-5' : ''} aria-hidden="true" />
			{favorites_remove()}
		{:else}
			<StarIcon class={cls ? 'size-5' : ''} aria-hidden="true" />
			{favorites_add()}
		{/if}
	</Button>
{/snippet}

{#snippet actions(cls: string)}
	{#if downloadHref}
		<Button class="{cls} col-span-2" onclick={() => openEntry(entry)}>
			<EyeIcon class="size-5" aria-hidden="true" />
			{action_open()}
		</Button>
		<Button variant="secondary" class={cls} href={downloadHref} download>
			<DownloadIcon class="size-5" aria-hidden="true" />
			{action_download()}
		</Button>
	{/if}
	{@render star(cls)}
	{#if place}
		<Button variant="secondary" class={cls} onclick={() => showInFolder(entry)}>
			{favorites_show_in_folder()}
		</Button>
	{/if}
	{#if explorer.mayChange}
		<Button variant="secondary" class={cls} onclick={() => startRename(entry.id)}>
			<PencilIcon class="size-5" aria-hidden="true" />
			{action_rename()}
		</Button>
		<Button variant="secondary" class={cls} onclick={() => startMove(entry.id)}>
			<MoveIcon class="size-5" aria-hidden="true" />
			{action_move_to()}
		</Button>
		{#if canShare()}
			<Button variant="secondary" class={cls} onclick={() => startShare(entry)}>
				<LinkIcon class="size-5" aria-hidden="true" />
				{share_action()}
			</Button>
		{/if}
		<Button
			variant="secondary"
			class="{cls} text-destructive"
			onclick={() => void trash(entry.id)}
		>
			<Trash2Icon class="size-5" aria-hidden="true" />
			{action_trash()}
		</Button>
	{/if}
{/snippet}
