<script lang="ts">
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import ExternalLinkIcon from '@lucide/svelte/icons/external-link';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import type { StorageFolderResponse, StorageItem, StorageReport } from '#lib/api/types.ts';
	import FileIcon from '#lib/components/app/FileIcon.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { canChange } from '#lib/files/explorer.svelte.ts';
	import { fromNode } from '#lib/files/model.ts';
	import { openFileHref, placeHref } from '#lib/files/nav.ts';
	import { spaces } from '#lib/files/spaces.svelte.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { crumbs, formatShare, share } from '#lib/storage/page-model.ts';

	/*
	 * The biggest folders of the space as a list, to go down into: a click on
	 * a folder shows what it holds (folders and files, biggest first, with
	 * what is below them), and the breadcrumb goes back up. Files in the
	 * list can be opened or moved to the trash.
	 */
	let {
		report,
		folder,
		status,
		ongo,
		ontrash
	}: {
		report: StorageReport;
		folder: StorageFolderResponse | null;
		status: 'idle' | 'loading' | 'error';
		ongo: (id: string | null) => void;
		ontrash: (file: StorageItem) => void;
	} = $props();

	// The map is its own chunk, fetched when the section first has something to draw.
	type FolderMap = typeof import('./StorageFolderMap.svelte').default;
	let FolderMap = $state.raw<FolderMap | null>(null);
	let mapFailed = $state(false);
	function loadMap(): void {
		if (FolderMap || mapFailed) return;
		import('./StorageFolderMap.svelte').then(
			(module) => (FolderMap = module.default),
			() => (mapFailed = true)
		);
	}

	const locale = $derived(getLocale());
	const spaceName = $derived(
		report.space.kind === 'personal' ? m.nav_my_files() : report.space.name
	);
	const trail = $derived(crumbs(spaceName, folder));
	const rows = $derived(folder ? folder.children : report.folders);
	// What the shares are of: the folder's own size, or the live part of the space.
	const whole = $derived(
		folder
			? folder.folder.totalBytes
			: report.folders.reduce((sum, f) => sum + f.totalBytes, report.rootFiles.bytes)
	);
	const mayTrash = $derived.by(() => {
		const space = spaces.list.find((s) => s.id === report.space.id);
		return space !== undefined && canChange(space.access, space.kind, space);
	});
	const wantsMap = $derived(
		status !== 'error' && (rows.length > 0 || (!folder && report.rootFiles.bytes > 0))
	);
	$effect(() => {
		if (wantsMap) loadMap();
	});
	const percent = (part: number) => formatShare(part, whole, locale, 1);
	const size = (bytes: number) => formatBytes(bytes, locale);
</script>

<!-- The addresses come from the explorer's helpers, which resolve them. -->
<!-- eslint-disable svelte/no-navigation-without-resolve -->
<div class="flex flex-wrap items-center gap-x-3 gap-y-1 md:px-2.5">
	<nav aria-label={m.stp_crumb_label()} class="min-w-0 flex-1">
		<ol class="m-0 flex list-none flex-wrap items-center gap-0.5 p-0 text-sm">
			{#each trail as crumb, index (crumb.id ?? 'root')}
				{const last = $derived(index === trail.length - 1)}
				<li class="flex min-w-0 items-center gap-0.5">
					{#if index > 0}
						<ChevronRightIcon class="size-4 text-muted-foreground" aria-hidden="true" />
					{/if}
					{#if last}
						<span aria-current="location" class="max-w-[24ch] truncate font-semibold">
							{crumb.name}
						</span>
					{:else}
						<button
							type="button"
							class="rounded max-w-[24ch] cursor-pointer truncate px-1 text-primary-ink hover:underline"
							onclick={() => ongo(crumb.id)}
						>
							{crumb.name}
						</button>
					{/if}
				</li>
			{/each}
		</ol>
	</nav>
	<Button
		variant="ghost"
		size="sm"
		href={placeHref(report.space, folder ? folder.folder.id : null)}
	>
		<ExternalLinkIcon aria-hidden="true" />
		{m.stp_folder_open()}
	</Button>
</div>

{#if folder && status === 'idle' && folder.partial}
	<p role="status" class="px-2.5 pt-2 text-sm text-muted-foreground">
		{m.stp_folder_partial()}
	</p>
{/if}

{#if wantsMap && !mapFailed}
	<div class="mt-2" data-map-slot>
		{#if FolderMap}
			<FolderMap
				items={rows}
				{whole}
				space={report.space}
				rootFiles={folder ? null : report.rootFiles}
				busy={status === 'loading'}
				ongo={(id) => ongo(id)}
			/>
		{:else}
			<div role="status" class="md:px-2.5">
				<span class="sr-only">{m.stp_map_loading()}</span>
				<Skeleton class="h-[340px] w-full rounded-lg" />
			</div>
		{/if}
	</div>
{/if}

<div class="mt-3" aria-busy={status === 'loading'}>
	{#if status === 'loading'}
		<ul aria-hidden="true" class="m-0 flex list-none flex-col gap-0.5 p-0">
			{#each { length: 4 }, index (index)}
				<li class="flex h-12 items-center gap-3 px-2.5">
					<Skeleton class="size-8 rounded-md" />
					<Skeleton class="h-4 w-1/3" />
				</li>
			{/each}
		</ul>
	{:else if status === 'error'}
		<p role="alert" class="px-2.5 py-3 text-sm text-destructive">{m.stp_folder_error()}</p>
	{:else if rows.length === 0 && (folder || report.rootFiles.files === 0)}
		<p class="px-2.5 py-3 text-sm text-muted-foreground">{m.stp_folder_empty()}</p>
	{:else}
		<ul aria-label={m.stp_folders_title()} class="m-0 flex list-none flex-col gap-0.5 p-0">
			{#each rows as item (item.id)}
				{const entry = $derived(fromNode(item))}
				<li
					class="group flex min-h-12 items-center gap-1 rounded-md hover:bg-accent"
					data-item-id={item.id}
				>
					{#if item.isDir}
						<button
							type="button"
							class="flex min-w-0 flex-1 cursor-pointer items-center gap-3 px-2.5 py-1.5 text-start"
							aria-label={m.stp_folder_descend({ name: item.name })}
							onclick={() => ongo(item.id)}
						>
							{@render body(item, entry)}
						</button>
					{:else}
						<div class="flex min-w-0 flex-1 items-center gap-3 px-2.5 py-1.5">
							{@render body(item, entry)}
						</div>
						<Button
							variant="ghost"
							size="icon"
							href={openFileHref(report.space, item)}
							aria-label={m.stp_action_open_named({ name: item.name })}
							title={m.action_open()}
						>
							<ExternalLinkIcon aria-hidden="true" />
						</Button>
						{#if mayTrash}
							<Button
								variant="ghost"
								size="icon"
								class="text-destructive"
								aria-label={m.stp_action_trash_named({ name: item.name })}
								title={m.action_trash()}
								onclick={() => ontrash(item)}
							>
								<Trash2Icon aria-hidden="true" />
							</Button>
						{/if}
					{/if}
				</li>
			{/each}
			{#if !folder && report.rootFiles.files > 0}
				<li class="flex min-h-12 items-center gap-3 px-2.5 py-1.5" data-root-files>
					<span class="min-w-0 flex-1 truncate font-medium text-muted-foreground">
						{m.stp_root_files()}
					</span>
					<span class="hidden text-sm text-muted-foreground tabular-nums sm:block">
						{m.stp_files_count({ count: report.rootFiles.files })}
					</span>
					<span class="w-20 text-end text-sm tabular-nums">
						{size(report.rootFiles.bytes)}
					</span>
					<span
						class="hidden w-14 text-end text-sm text-muted-foreground tabular-nums sm:block"
					>
						{percent(report.rootFiles.bytes)}
					</span>
				</li>
			{/if}
		</ul>
	{/if}
</div>
<!-- eslint-enable svelte/no-navigation-without-resolve -->

{#snippet body(item: StorageItem, entry: ReturnType<typeof fromNode>)}
	<FileIcon kind={entry.kind} class="size-8 rounded-md" iconClass="size-[18px]" />
	<span class="min-w-0 flex-1">
		<span class="block truncate font-medium" title={item.name}>{item.name}</span>
		<span class="mt-1 block h-1.5 max-w-60 overflow-hidden rounded-full bg-border-strong">
			<span
				class="block h-full rounded-full bg-primary"
				style:width={`${share(item.totalBytes, whole) * 100}%`}
			></span>
		</span>
	</span>
	{#if item.isDir}
		<span class="hidden text-sm text-muted-foreground tabular-nums sm:block">
			{m.stp_files_count({ count: item.totalFiles })}
		</span>
	{/if}
	<span class="w-20 text-end text-sm tabular-nums">{size(item.totalBytes)}</span>
	<span class="hidden w-14 text-end text-sm text-muted-foreground tabular-nums sm:block">
		{percent(item.totalBytes)}
	</span>
{/snippet}
