<script lang="ts">
	import UploadIcon from '@lucide/svelte/icons/upload';
	import { untrack } from 'svelte';
	import { replaceState } from '$app/navigation';
	import { page } from '$app/state';
	import DetailsBody from '#lib/components/app/DetailsBody.svelte';
	import DetailsPanel from '#lib/components/app/DetailsPanel.svelte';
	import ExplorerError from '#lib/components/app/ExplorerError.svelte';
	import FileList from '#lib/components/app/FileList.svelte';
	import SelectionBar from '#lib/components/app/SelectionBar.svelte';
	import SpaceBanner from '#lib/components/app/SpaceBanner.svelte';
	import { toast } from 'svelte-sonner';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import * as Sheet from '#lib/components/ui/sheet/index.ts';
	import { timeMachine } from '#lib/history/mode.svelte.ts';
	import { prefetchOnAim } from '#lib/files/aim.ts';
	// Copy, Cut and Paste of the layout's keys and events: registered as the explorer loads (clip-host.ts).
	import '#lib/files/clip-events.ts';
	import { drag, dropZone } from '#lib/files/drag.svelte.ts';
	import { explorer, files, type Collection } from '#lib/files/explorer.svelte.ts';
	import { countByType } from '#lib/files/model.ts';
	import {
		details_close,
		details_label,
		drop_overlay,
		files_count,
		files_list_label,
		folders_count,
		list_summary,
		no_results,
		err_network,
		results_count
	} from '#lib/paraglide/messages.js';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import { isScanning } from '#lib/storage/mounts.ts';
	import { viewer } from '#lib/preview/viewer.svelte.ts';

	/*
	 * The explorer of one place: a folder (`folderId`), the root of a space
	 * (`spaceId`), a collection (the recent files, the favorites) or, with
	 * none, "My files". The explorer's routes render it.
	 */
	let {
		folderId,
		spaceId,
		collection
	}: { folderId?: string; spaceId?: number; collection?: Collection } = $props();

	/*
	 * The place is opened before the page is drawn: an effect runs after the
	 * first draw, so the list of the place left (still in the store) would be
	 * drawn row by row, then thrown away for the new one (#174).
	 */
	let opened = $state.raw(
		untrack(() => {
			const location = { folderId, spaceId, collection };
			void explorer.open(location);
			return location;
		})
	);
	/*
	 * The page stays from one explorer route to the next (#199): the next
	 * place is opened before anything is drawn, in the same pass, so the list
	 * goes straight from the rows of the place left to the rows of the new one.
	 */
	$effect.pre(() => {
		const location = { folderId, spaceId, collection };
		untrack(() => {
			shell.sheetOpen = false;
			const was = opened;
			if (
				location.folderId === was.folderId &&
				location.spaceId === was.spaceId &&
				location.collection === was.collection
			)
				return;
			opened = location;
			void explorer.open(location);
		});
	});

	const ready = $derived(explorer.status === 'ready');

	/** The time machine's code; when the network drops on the way, the bar closes and says so. */
	function loadHistoryView() {
		return import('#lib/history/HistoryView.svelte').catch((error: unknown) => {
			timeMachine.close();
			toast.error(err_network());
			throw error;
		});
	}

	// `?open=<id>` (a card of the home page): once the folder is on screen, the
	// file opens in the viewer, or is selected when it has no preview; the
	// address then loses the parameter, so going back does not open it again.
	$effect(() => {
		const id = page.url.searchParams.get('open');
		if (!ready || !id) return;
		untrack(() => {
			viewer.reveal(id);
			const url = new URL(page.url.href);
			url.searchParams.delete('open');
			// The address on screen, without ?open: already resolved.
			// eslint-disable-next-line svelte/no-navigation-without-resolve
			replaceState(url, page.state);
		});
	});

	// `?select=<id>` ("Show" on a finished task of the Activity panel): once the
	// folder is on screen, the result is selected, so it stands out; the address
	// then loses the parameter.
	$effect(() => {
		const id = page.url.searchParams.get('select');
		if (!ready || !id) return;
		untrack(() => {
			// The result of a task may have arrived since the folder was read: look again once.
			const reveal = (): void => {
				if (!files.visible.some((entry) => entry.id === id)) return;
				files.select(id);
				files.arrive(id);
			};
			if (files.visible.some((entry) => entry.id === id)) reveal();
			else void explorer.reload().then(reveal);
			const url = new URL(page.url.href);
			url.searchParams.delete('select');
			// eslint-disable-next-line svelte/no-navigation-without-resolve
			replaceState(url, page.state);
		});
	});

	// A mounted space that is being scanned fills up: look again every few seconds.
	const SCAN_POLL_MS = 5000;
	$effect(() => {
		if (!isScanning(explorer.space?.scan)) return;
		const timer = setInterval(() => void explorer.reload(), SCAN_POLL_MS);
		return () => clearInterval(timer);
	});

	const summary = $derived.by(() => {
		if (files.query.trim()) {
			return files.visible.length
				? results_count({ count: files.visible.length })
				: no_results();
		}
		const { folders, files: count } = countByType(files.visible);
		return list_summary({
			folders: folders_count({ count: folders }),
			files: files_count({ count })
		});
	});

	// Dropping files anywhere on the page sends them to the folder on screen.
	const zone = $derived({
		key: 'page',
		move:
			ready && !timeMachine.past
				? {
						id: explorer.folder?.id ?? null,
						spaceId: explorer.space?.id ?? 0,
						path: explorer.path,
						name: explorer.title
					}
				: null,
		upload: explorer.mayUpload ? explorer.target : null
	});
	const dropping = $derived(drag.over?.key === 'page' && drag.over.kind === 'upload');
</script>

{#snippet list()}
	{#if explorer.status === 'error'}
		<ExplorerError />
	{:else}
		<FileList />
	{/if}
{/snippet}

<svelte:head>
	<title>{ready ? explorer.title : ''} · Orrby</title>
</svelte:head>

<!-- data-file-list: where the focus lands when the row that had it is gone (move.ts). -->
<section
	aria-label={files_list_label()}
	data-file-list
	tabindex="-1"
	class="relative flex min-w-0 flex-1 flex-col px-4 pt-5 outline-none max-md:pt-3"
	{@attach dropZone(() => zone)}
	{@attach prefetchOnAim}
>
	<div class="flex min-h-7 items-baseline gap-3 pb-3.5 max-md:pb-3 md:px-2.5">
		{#if ready}
			<h1 class="text-xl font-bold tracking-tight max-md:sr-only">{explorer.title}</h1>
			{#if !timeMachine.past}
				<p class="text-muted-foreground max-md:text-sm">{summary}</p>
			{/if}
		{:else if explorer.status === 'loading'}
			<Skeleton class="h-6 w-44 max-md:hidden" />
		{/if}
	</div>
	{#if ready}
		<SpaceBanner />
	{/if}
	{#if !timeMachine.past}<SelectionBar />{/if}
	{#if timeMachine.open && ready}
		<!-- The time machine is its own chunk, fetched by the first click on the clock. -->
		{#await loadHistoryView()}
			{@render list()}
		{:then { default: HistoryView }}
			<!--
				It works on the folder it was opened on: a new one for each place, made once the place is
				on screen (a place not seen before only replaces the folder when its answer comes, and
				until then the live list shows the loading).
			-->
			{#key `${explorer.collection ?? ''}/${explorer.space?.id ?? ''}/${explorer.folder?.id ?? ''}`}
				<HistoryView live={list} />
			{/key}
		{:catch}
			{@render list()}
		{/await}
	{:else}
		{@render list()}
	{/if}

	{#if dropping}
		<div
			class="pointer-events-none absolute inset-2 z-10 grid place-items-center rounded-xl border-2 border-dashed border-primary bg-primary-soft/80"
		>
			<p class="flex items-center gap-2 text-lg font-semibold text-primary-ink">
				<UploadIcon class="size-5" aria-hidden="true" />
				{drop_overlay({ folder: explorer.title })}
			</p>
		</div>
	{/if}
</section>

{#if !shell.isPhone && shell.detailsOpen && !timeMachine.past}
	<DetailsPanel />
{/if}

{#if shell.isPhone}
	<Sheet.Root bind:open={shell.sheetOpen}>
		<Sheet.Content side="bottom" aria-labelledby="sheet-name" class="gap-3 px-5 pb-6">
			<Sheet.Description class="sr-only">{details_label()}</Sheet.Description>
			<Sheet.Close
				class="mx-auto -my-2 grid h-11 w-full cursor-pointer place-items-center"
				aria-label={details_close()}
			>
				<span class="block h-1 w-10 rounded-xs bg-border-strong"></span>
			</Sheet.Close>
			{#if files.selected}
				<DetailsBody entry={files.selected} headingId="sheet-name" sheet />
			{/if}
		</Sheet.Content>
	</Sheet.Root>
{/if}
