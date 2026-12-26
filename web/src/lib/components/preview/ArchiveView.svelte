<script lang="ts">
	import ChevronRightIcon from '@lucide/svelte/icons/chevron-right';
	import DownloadIcon from '@lucide/svelte/icons/download';
	import LockIcon from '@lucide/svelte/icons/lock';
	import FileIcon from '#lib/components/app/FileIcon.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { ApiError } from '#lib/api/client.ts';
	import type { ArchiveListing } from '#lib/api/types.ts';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import { exactDate, relativeDate } from '#lib/files/labels.ts';
	import { kindOf, type FileEntry } from '#lib/files/model.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import {
		action_download,
		viewer_archive_empty,
		viewer_archive_encrypted,
		viewer_archive_encrypted_file,
		viewer_archive_extracted,
		viewer_archive_files,
		viewer_archive_folders,
		viewer_archive_label,
		viewer_archive_more,
		viewer_archive_too_large,
		viewer_archive_truncated,
		viewer_loading
	} from '#lib/paraglide/messages.js';
	import {
		buildTree,
		initialOpen,
		visibleRows,
		type ArchiveFolder
	} from '#lib/preview/archive.ts';
	import { cn } from '#lib/utils.ts';
	import { SvelteSet } from 'svelte/reactivity';
	import Fallback from './Fallback.svelte';

	/*
	 * What a ZIP, TAR or TAR.GZ holds, as a tree: folders with their size and
	 * file count, files with their size and date. The server reads the index
	 * only and extracts nothing; the names come escaped and are shown as text
	 * (Svelte escapes them, <bdi> keeps a right-to-left name from reordering
	 * its neighbours).
	 */
	let { entry }: { entry: FileEntry } = $props();

	/** Rows drawn at first, and added by each "Show more": 10,000 at once is slow. */
	const PAGE = 500;

	let phase = $state<'loading' | 'ready' | 'unsupported' | 'too-large' | 'failed'>('loading');
	let listing = $state.raw<ArchiveListing | null>(null);
	let tree = $state.raw<ArchiveFolder | null>(null);
	/** The folders open; a SvelteSet, so a toggle redraws only what it changes. */
	const open = new SvelteSet<string>();
	let limit = $state(PAGE);
	let attempt = $state(0);

	$effect(() => {
		void attempt;
		const id = entry.id;
		let cancelled = false;
		phase = 'loading';
		explorer.api.listArchive(id).then(
			(result) => {
				if (cancelled) return;
				const root = buildTree(
					result.entries,
					new Intl.Collator(getLocale(), { numeric: true })
				);
				listing = result;
				tree = root;
				open.clear();
				for (const id of initialOpen(root)) open.add(id);
				limit = PAGE;
				phase = 'ready';
			},
			(error: unknown) => {
				if (cancelled) return;
				const code = error instanceof ApiError ? error.code : null;
				phase =
					code === 'archive_unsupported'
						? 'unsupported'
						: code === 'archive_too_large'
							? 'too-large'
							: 'failed';
			}
		);
		return () => {
			cancelled = true;
		};
	});

	const view = $derived(tree ? visibleRows(tree, open, limit) : { rows: [], more: false });
	const now = new Date();

	function toggle(id: string) {
		if (!open.delete(id)) open.add(id);
	}

	function size(bytes: number): string {
		return formatBytes(bytes, getLocale());
	}
</script>

{#if phase === 'failed'}
	<Fallback {entry} failed onretry={() => attempt++} />
{:else if phase === 'unsupported'}
	<Fallback {entry} />
{:else if phase === 'too-large'}
	<div class="grid size-full place-items-center p-6">
		<div
			class="flex w-full max-w-sm flex-col items-center gap-4 rounded-xl bg-card p-8 text-center text-card-foreground shadow-overlay"
		>
			<FileIcon kind="archive" class="rounded-2xl size-20" iconClass="size-9" />
			<p class="text-lg font-bold">{viewer_archive_too_large()}</p>
			<Button href={explorer.api.downloadUrl(entry.id)} download>
				<DownloadIcon aria-hidden="true" />
				{action_download()}
			</Button>
		</div>
	</div>
{:else if phase === 'loading' || !listing || !tree}
	<p role="status" class="grid size-full place-items-center text-sm text-white/80">
		{viewer_loading()}
	</p>
{:else}
	<div class="mx-auto flex size-full max-w-5xl flex-col p-4 max-md:p-0">
		<section
			aria-label={viewer_archive_label({ name: entry.name })}
			class="flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg bg-card text-card-foreground shadow-overlay max-md:rounded-none"
		>
			<header class="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-b px-4 py-3">
				<span
					class="rounded-md bg-file-archive-soft px-2 py-0.5 text-xs font-bold tracking-wide text-file-archive"
				>
					{listing.format.toUpperCase()}
				</span>
				<p class="text-sm text-muted-foreground">
					{viewer_archive_files({ count: tree.fileCount })} · {viewer_archive_folders({
						count: tree.folderCount
					})} · {viewer_archive_extracted({ size: size(tree.size) })}
				</p>
			</header>
			{#if listing.truncated}
				<p
					role="status"
					class="shrink-0 border-b bg-warning-soft px-4 py-2 text-sm font-medium text-warning"
				>
					{viewer_archive_truncated({
						count: listing.entries.length.toLocaleString(getLocale())
					})}
				</p>
			{/if}
			{#if listing.encrypted}
				<p
					class="flex shrink-0 items-center gap-2 border-b px-4 py-2 text-sm text-muted-foreground"
				>
					<LockIcon class="size-4 shrink-0" aria-hidden="true" />
					{viewer_archive_encrypted()}
				</p>
			{/if}
			{#if view.rows.length === 0}
				<p class="p-6 text-muted-foreground">{viewer_archive_empty()}</p>
			{:else}
				<div class="min-h-0 flex-1 overflow-auto py-1">
					<ul>
						{#each view.rows as row (row.node.id)}
							{const node = $derived(row.node)}
							<li
								class="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-3 py-1 pe-4 text-sm sm:grid-cols-[minmax(0,1fr)_auto_7rem]"
								style:padding-inline-start={`${0.75 + Math.min(row.depth, 12) * 1.25}rem`}
							>
								{#if node.kind === 'folder'}
									<button
										type="button"
										class="flex min-w-0 items-center gap-2 rounded-md py-0.5 pe-2 text-start hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring"
										aria-expanded={row.open}
										onclick={() => toggle(node.id)}
									>
										<ChevronRightIcon
											class={cn(
												'size-4 shrink-0 text-muted-foreground transition-transform',
												row.open && 'rotate-90'
											)}
											aria-hidden="true"
										/>
										<FileIcon
											kind="folder"
											class="size-7 shrink-0 rounded-md"
											iconClass="size-4"
										/>
										<bdi class="truncate font-medium" title={node.name}>
											{node.name}
										</bdi>
										<span class="shrink-0 text-xs text-muted-foreground">
											{viewer_archive_files({ count: node.fileCount })}
										</span>
									</button>
								{:else}
									<div class="flex min-w-0 items-center gap-2 ps-6">
										<FileIcon
											kind={kindOf(node.name, '')}
											class="size-7 shrink-0 rounded-md"
											iconClass="size-4"
										/>
										<bdi class="truncate" title={node.name}>{node.name}</bdi>
										{#if node.encrypted}
											<LockIcon
												class="size-4 shrink-0 text-muted-foreground"
												role="img"
												aria-label={viewer_archive_encrypted_file()}
											/>
										{/if}
									</div>
								{/if}
								<span class="text-end text-muted-foreground tabular-nums">
									{size(node.size)}
								</span>
								<span
									class="text-end text-muted-foreground max-sm:hidden"
									title={node.modifiedAt
										? exactDate(new Date(node.modifiedAt))
										: undefined}
								>
									{node.modifiedAt
										? relativeDate(new Date(node.modifiedAt), now)
										: ''}
								</span>
							</li>
						{/each}
					</ul>
					{#if view.more}
						<div class="flex justify-center p-3">
							<Button variant="secondary" onclick={() => (limit += PAGE)}>
								{viewer_archive_more()}
							</Button>
						</div>
					{/if}
				</div>
			{/if}
		</section>
	</div>
{/if}
