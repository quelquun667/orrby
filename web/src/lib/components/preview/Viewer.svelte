<script lang="ts">
	import LinkedItems from '#lib/components/app/LinkedItems.svelte';
	import { Dialog as DialogPrimitive } from 'bits-ui';
	import ChevronLeftIcon from '@lucide/svelte/icons/chevron-left';
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import DownloadIcon from '@lucide/svelte/icons/download';
	import InfoIcon from '@lucide/svelte/icons/info';
	import PencilIcon from '@lucide/svelte/icons/pencil';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import XIcon from '@lucide/svelte/icons/x';
	import { startRename } from '#lib/files/actions-gate.ts';
	import { trash } from '#lib/files/quick-actions.ts';
	import { explorer, files } from '#lib/files/explorer.svelte.ts';
	import { exactDate, sizeLabel, typeLabel } from '#lib/files/labels.ts';
	import {
		action_close,
		action_details,
		action_download,
		action_rename,
		action_trash,
		col_modified,
		col_size,
		details_created,
		details_location,
		viewer_label,
		viewer_next,
		viewer_position,
		viewer_previous
	} from '#lib/paraglide/messages.js';
	import { stepForKey } from '#lib/preview/media.ts';
	import { viewerReaderFor } from '#lib/preview/reader.ts';
	import { VIEWER_BUTTON } from '#lib/preview/ui.ts';
	import { focusRow, viewer } from '#lib/preview/viewer.svelte.ts';
	import { isTyping } from '#lib/shell/keys.ts';
	import { cn } from '#lib/utils.ts';
	import ArchiveView from './ArchiveView.svelte';
	import Fallback from './Fallback.svelte';
	import ImageView from './ImageView.svelte';
	import MarkdownView from './MarkdownView.svelte';
	import MediaView from './MediaView.svelte';
	import ModelView from './ModelView.svelte';
	import PdfView from './PdfView.svelte';
	import SvgView from './SvgView.svelte';
	import TextView from './TextView.svelte';

	/*
	 * The full-screen viewer of a file of the folder on screen: a dialog on a
	 * dark ground with a bar (name, position, actions), the reader that fits
	 * the file, and the arrows to its neighbours. The focus goes to the first
	 * control and stays inside; Escape closes and the focus returns to the file.
	 * It fades in but does not fade out: a full-screen black ground that lingers
	 * 120 ms after Escape reads as a lag, so closing removes it at the next frame.
	 */
	const entry = $derived(viewer.entry);
	/**
	 * The file whose picture or player failed, and why. A network failure gets
	 * the "could not load" card with a retry; a file the browser cannot play
	 * gets the card of a type without a preview, with the download.
	 */
	let failure = $state<{ id: string; reason: 'unsupported' | 'network' } | null>(null);
	const failed = $derived(entry !== null && failure?.id === entry.id ? failure.reason : null);
	const reader = $derived(entry ? viewerReaderFor(entry.name, entry.mime) : 'fallback');
	const location = $derived(
		[explorer.rootLabel, ...explorer.path.map((p) => p.name)].join(' / ')
	);

	// A file that left the list (deleted) hands over to its neighbour, or the viewer closes.
	$effect(() => {
		void files.visible;
		void explorer.status;
		viewer.follow();
	});

	function onkeydown(event: KeyboardEvent) {
		if (event.defaultPrevented || event.ctrlKey || event.metaKey || event.altKey) return;
		// Keys belong to a field being typed in (the PDF page number, for one).
		if (isTyping(event.target)) return;
		if (event.key === 'i' || event.key === 'I') {
			event.preventDefault();
			viewer.detailsOpen = !viewer.detailsOpen;
		} else {
			const onPlayer =
				event.target instanceof Element && event.target.matches('video, audio');
			const side = stepForKey(event.key, onPlayer);
			if (side) {
				event.preventDefault();
				viewer.step(side);
			}
		}
	}

	/** Gives the focus back to the row of the file last shown, which the selection follows. */
	function onCloseAutoFocus(event: Event) {
		event.preventDefault();
		focusRow(files.selectedId);
	}

	function onswipe(side: 'previous' | 'next') {
		viewer.step(side);
	}
</script>

<DialogPrimitive.Root bind:open={() => viewer.openId !== null, (open) => !open && viewer.close()}>
	<DialogPrimitive.Portal>
		<DialogPrimitive.Content
			aria-label={viewer_label()}
			{onkeydown}
			{onCloseAutoFocus}
			class="fixed inset-0 z-50 flex flex-col bg-black text-white outline-none data-[state=open]:animate-[ui-fade-in_var(--duration-base)_var(--easing-out)_both]"
		>
			<DialogPrimitive.Title class="sr-only">
				{entry?.name ?? viewer_label()}
			</DialogPrimitive.Title>
			<DialogPrimitive.Description class="sr-only">
				{entry ? typeLabel(entry) : ''}
			</DialogPrimitive.Description>

			<header
				class="flex h-14 shrink-0 items-center gap-1 border-b border-white/10 px-2 max-md:h-12"
			>
				<DialogPrimitive.Close
					class={VIEWER_BUTTON}
					aria-label={action_close()}
					title={action_close()}
				>
					<XIcon aria-hidden="true" />
				</DialogPrimitive.Close>
				<div class="mx-2 flex min-w-0 flex-1 flex-col">
					<span
						class="truncate text-base leading-tight font-semibold"
						title={entry?.name}
					>
						{entry?.name}
					</span>
					{#if entry}
						<span class="truncate text-xs text-white/70 tabular-nums">
							{viewer_position({
								index: viewer.index + 1,
								count: viewer.list.length
							})}
							· {sizeLabel(entry)}
						</span>
					{/if}
				</div>
				{#if entry}
					<!-- A download link: the API's address, not a page of the app. -->
					<!-- eslint-disable svelte/no-navigation-without-resolve -->
					<a
						class={VIEWER_BUTTON}
						href={explorer.api.downloadUrl(entry.id)}
						download
						aria-label={action_download()}
						title={action_download()}
					>
						<DownloadIcon aria-hidden="true" />
					</a>
					<!-- eslint-enable svelte/no-navigation-without-resolve -->
					{#if explorer.mayChange}
						<button
							type="button"
							class={VIEWER_BUTTON}
							aria-label={action_rename()}
							title={action_rename()}
							onclick={() => startRename(entry.id)}
						>
							<PencilIcon aria-hidden="true" />
						</button>
						<button
							type="button"
							class={VIEWER_BUTTON}
							aria-label={action_trash()}
							title={action_trash()}
							onclick={() => void trash(entry.id)}
						>
							<Trash2Icon aria-hidden="true" />
						</button>
					{/if}
					<button
						type="button"
						class={cn(VIEWER_BUTTON, viewer.detailsOpen && 'bg-white/20')}
						aria-label={action_details()}
						title={action_details()}
						aria-pressed={viewer.detailsOpen}
						onclick={() => (viewer.detailsOpen = !viewer.detailsOpen)}
					>
						<InfoIcon aria-hidden="true" />
					</button>
				{/if}
			</header>

			<div class="relative flex min-h-0 flex-1">
				<div class="relative min-w-0 flex-1">
					{#if entry}
						{#key entry.id}
							{#if failed !== null && (reader === 'image' || reader === 'video' || reader === 'audio')}
								<Fallback
									{entry}
									failed={failed === 'network'}
									onretry={() => (failure = null)}
								/>
							{:else if reader === 'image'}
								<ImageView
									src={explorer.api.contentUrl(entry.id)}
									thumb={entry.thumbnail === 'ready'
										? explorer.api.thumbnailUrl(entry.id, 1024)
										: null}
									alt={entry.name}
									{onswipe}
									onfail={() => (failure = { id: entry.id, reason: 'network' })}
								/>
							{:else if reader === 'svg'}
								<SvgView {entry} {onswipe} />
							{:else if reader === 'video' || reader === 'audio'}
								<MediaView
									{entry}
									kind={reader}
									src={explorer.api.contentUrl(entry.id)}
									poster={entry.thumbnail === 'ready'
										? explorer.api.thumbnailUrl(entry.id, 1024)
										: null}
									onfail={(reason) => (failure = { id: entry.id, reason })}
								/>
							{:else if reader === 'pdf'}
								<PdfView {entry} />
							{:else if reader === 'archive'}
								<ArchiveView {entry} />
							{:else if reader === 'model'}
								<ModelView
									name={entry.name}
									mime={entry.mime}
									size={entry.bytes}
									contentUrl={explorer.api.contentUrl(entry.id)}
									relatedUrl={(path) => explorer.api.relatedUrl(entry.id, path)}
									downloadUrl={explorer.api.downloadUrl(entry.id)}
								/>
							{:else if reader === 'markdown'}
								<MarkdownView {entry} />
							{:else if reader === 'text'}
								<TextView {entry} />
							{:else}
								<Fallback {entry} />
							{/if}
						{/key}
					{/if}

					{#each [{ side: 'previous', label: viewer_previous, icon: ChevronLeftIcon, edge: 'start-3' }, { side: 'next', label: viewer_next, icon: ChevronRightIcon, edge: 'end-3' }] as arrow (arrow.side)}
						{const Icon = $derived(arrow.icon)}
						<button
							type="button"
							class={cn(
								VIEWER_BUTTON,
								'absolute top-1/2 z-10 size-11 -translate-y-1/2 bg-black/60 max-md:hidden',
								arrow.edge
							)}
							aria-label={arrow.label()}
							title={arrow.label()}
							disabled={viewer.nav[arrow.side as 'previous' | 'next'] === null}
							onclick={() => viewer.step(arrow.side as 'previous' | 'next')}
						>
							<Icon aria-hidden="true" />
						</button>
					{/each}
				</div>

				{#if viewer.detailsOpen && entry}
					<aside
						aria-label={action_details()}
						class="absolute inset-x-0 bottom-0 z-20 max-h-[60%] overflow-auto border-t bg-card p-4 text-card-foreground shadow-overlay md:static md:max-h-none md:w-80 md:shrink-0 md:border-s md:border-t-0"
					>
						<h2 class="text-lg font-bold break-all">{entry.name}</h2>
						<p class="mt-0.5 text-muted-foreground">{typeLabel(entry)}</p>
						<dl class="mt-3 flex flex-col gap-2.5 border-t pt-3">
							<div class="flex justify-between gap-3">
								<dt class="text-muted-foreground">{col_size()}</dt>
								<dd class="text-end font-medium">{sizeLabel(entry)}</dd>
							</div>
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
					</aside>
				{/if}
			</div>
		</DialogPrimitive.Content>
	</DialogPrimitive.Portal>
</DialogPrimitive.Root>
