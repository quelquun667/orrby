<script lang="ts">
	import HardDriveIcon from '@lucide/svelte/icons/hard-drive';
	import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import { STORAGE_AGES } from '#lib/api/types.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { spaceHref } from '#lib/files/nav.ts';
	import { spaces } from '#lib/files/spaces.svelte.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { historyAdded } from '#lib/history/availability.ts';
	import { formatBytes, formatExactDate, formatRelativeTime } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { tellTrashed, trashFromPage } from '#lib/storage/page-actions.ts';
	import { AGE_LABELS, CATEGORY_COLORS, CATEGORY_LABELS } from '#lib/storage/page-labels.ts';
	import {
		formatShare,
		historyUsageView,
		onlyExtension,
		share,
		usedCategories
	} from '#lib/storage/page-model.ts';
	import type { StoragePageStore } from '#lib/storage/page.svelte.ts';
	import StorageDuplicates from './StorageDuplicates.svelte';
	import StorageExtensions from './StorageExtensions.svelte';
	import StorageFileTable from './StorageFileTable.svelte';
	import StorageFolders from './StorageFolders.svelte';

	/*
	 * The Storage page: where the room of one space goes (by type, by
	 * extension, in folders you can go down into), then what could be
	 * freed (duplicates, old files, the biggest files). Everything shown is
	 * what the API counted; nothing here adds up on its own except the shares.
	 */
	let {
		store,
		spaceId,
		onselectspace
	}: {
		store: StoragePageStore;
		/** The space asked for in the address; undefined is the personal one. */
		spaceId?: number;
		onselectspace: (id: number) => void;
	} = $props();

	$effect(() => {
		const id = spaceId;
		untrack(() => store.open(id));
	});

	const locale = $derived(getLocale());
	const report = $derived(store.report);
	const now = new Date();
	let extension = $state<string | null>(null);
	// A look at another space starts with no filter.
	$effect(() => {
		void spaceId;
		extension = null;
	});

	const size = (bytes: number) => formatBytes(bytes, locale);
	const split = (bytes: number) => size(bytes).split(' ');
	const percent = (part: number, whole: number) => formatShare(part, whole, locale);

	// The room of the old versions, with the History component added only (owner's decision, 2026-12-03).
	$effect(() => {
		const on = historyAdded(session.addons);
		untrack(() => void store.showHistory(on));
	});
	const history = $derived(historyUsageView(store.historyUsage, report?.space.id));

	const layers = $derived(report ? usedCategories(report) : []);
	const spaceRow = $derived(
		report ? spaces.list.find((s) => s.id === report.space.id) : undefined
	);
	// Only the owner's own space has a quota, and the trash counts in it.
	const quota = $derived(
		report?.space.kind === 'personal' ? (spaceRow?.quotaBytes ?? null) : null
	);
	const trashBytes = $derived(report?.categories.find((c) => c.category === 'trash')?.bytes ?? 0);
	const biggest = $derived(report ? onlyExtension(report.biggestFiles, extension) : []);
	const empty = $derived(report !== null && report.totalFiles === 0);
	const selectedSpace = $derived(report?.space.id ?? spaceId ?? spaces.personal?.id);
	const spaceLabel = (s: { kind: string; name: string }) =>
		s.kind === 'personal' ? m.nav_my_files() : s.name;
	const extensionName = (e: string) => (e === '' ? m.stp_ext_none() : `.${e}`);
</script>

<svelte:head>
	<title>{m.nav_storage()} · Orrby</title>
</svelte:head>

<section
	aria-labelledby="stp-title"
	class="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto"
	data-storage-page
>
	<div class="mx-auto flex w-full max-w-5xl flex-col gap-8 px-4 pt-5 pb-28 max-md:pt-3 md:px-8">
		<header class="flex flex-wrap items-center gap-x-4 gap-y-2">
			<h1 id="stp-title" class="min-w-0 flex-1 text-xl font-bold tracking-tight">
				{m.stp_title()}
			</h1>
			{#if spaces.list.length > 1}
				<label class="flex items-center gap-2 text-sm text-muted-foreground">
					<span class="max-sm:sr-only">{m.stp_space_label()}</span>
					<select
						class="h-10 max-w-60 rounded-md border bg-card px-2.5 text-base text-foreground pointer-coarse:h-11"
						value={selectedSpace}
						onchange={(event) => onselectspace(Number(event.currentTarget.value))}
					>
						{#each spaces.list as s (s.id)}
							<option value={s.id}>{spaceLabel(s)}</option>
						{/each}
					</select>
				</label>
			{/if}
			{#if report}
				<span class="text-sm text-muted-foreground" data-computed-at>
					{m.stp_updated({
						when: formatRelativeTime(new Date(report.computedAt), now, locale)
					})}
				</span>
				<Button
					variant="secondary"
					size="sm"
					disabled={store.refreshing}
					onclick={() => void store.refresh()}
				>
					<RefreshCwIcon
						class={store.refreshing ? 'animate-spin' : ''}
						aria-hidden="true"
					/>
					{m.stp_refresh()}
				</Button>
			{/if}
		</header>

		{#if store.status === 'loading'}
			<div role="status" aria-busy="true" class="flex flex-col gap-4">
				<span class="sr-only">{m.stp_loading()}</span>
				<div aria-hidden="true" class="flex flex-col gap-4">
					<Skeleton class="h-14 w-60" />
					<Skeleton class="h-11 w-full rounded-lg" />
					<Skeleton class="h-24 w-full rounded-lg" />
					<Skeleton class="h-48 w-full rounded-lg" />
				</div>
			</div>
		{:else if store.status === 'error' || !report}
			<div role="alert" class="flex flex-col items-center gap-2.5 px-6 pt-10 text-center">
				<span
					class="grid size-14 place-items-center rounded-full bg-secondary text-muted-foreground"
				>
					<HardDriveIcon class="size-6" aria-hidden="true" />
				</span>
				<h2 class="mt-1.5 text-lg font-bold">
					{store.failure === 'space_offline'
						? m.stp_offline_title()
						: store.failure === 'not_found' || store.failure === 'forbidden'
							? m.stp_not_found_title()
							: m.stp_error_title()}
				</h2>
				<p class="text-muted-foreground">
					{store.failure === 'space_offline'
						? m.stp_offline_text()
						: store.failure === 'not_found' || store.failure === 'forbidden'
							? m.stp_not_found_text()
							: m.stp_error_text()}
				</p>
				{#if store.failure === 'not_found' || store.failure === 'forbidden'}
					<Button class="mt-2 max-md:h-12" href={spaceHref(spaces.personal)}>
						{m.stp_to_my_files()}
					</Button>
				{:else}
					<Button class="mt-2 max-md:h-12" onclick={() => store.open(spaceId)}>
						{m.action_retry()}
					</Button>
				{/if}
			</div>
		{:else if empty}
			<div role="status" class="flex flex-col items-center gap-2.5 px-6 pt-10 text-center">
				<span
					class="grid size-14 place-items-center rounded-full bg-secondary text-muted-foreground"
				>
					<HardDriveIcon class="size-6" aria-hidden="true" />
				</span>
				<h2 class="mt-1.5 text-lg font-bold">{m.stp_empty_title()}</h2>
				<p class="text-muted-foreground">{m.stp_empty_text()}</p>
			</div>
		{:else}
			{#if report.partial}
				<div
					role="status"
					class="flex flex-wrap items-center gap-3 rounded-lg border border-warning/40 bg-warning-soft px-4 py-3"
					data-partial
				>
					<TriangleAlertIcon class="size-5 shrink-0 text-warning" aria-hidden="true" />
					<div class="min-w-0 flex-1">
						<p class="font-semibold">{m.stp_partial_title()}</p>
						<p class="text-sm text-muted-foreground">{m.stp_partial_text()}</p>
					</div>
					<Button
						variant="secondary"
						size="sm"
						disabled={store.refreshing}
						onclick={() => void store.refresh()}
					>
						{m.stp_partial_retry()}
					</Button>
				</div>
			{/if}

			<section aria-labelledby="stp-used" class="flex flex-col gap-4">
				<h2 id="stp-used" class="sr-only">
					{m.stp_used_title({ space: spaceLabel(report.space) })}
				</h2>
				<div class="flex flex-col gap-1">
					<p class="flex flex-wrap items-baseline gap-x-2">
						<span
							class="text-5xl leading-none font-bold tracking-tight tabular-nums max-sm:text-4xl"
							data-total
						>
							{split(report.totalBytes)[0]}
						</span>
						<span class="text-2xl font-bold">{split(report.totalBytes)[1]}</span>
						<span class="text-muted-foreground">
							{quota === null
								? m.stp_used_plain()
								: m.stp_used_of({ total: size(quota) })}
						</span>
					</p>
					<p class="text-sm text-muted-foreground" data-total-files>
						{m.stp_files_count({ count: report.totalFiles })}{quota === null
							? ''
							: `, ${m.stp_free({ size: size(Math.max(0, quota - report.totalBytes)) })}`}
					</p>
				</div>

				<div
					role="img"
					aria-label={m.stp_bar_label()}
					class="flex h-11 w-full gap-0.5 overflow-hidden rounded-lg"
				>
					{#each layers as layer (layer.category)}
						<span
							class="block h-full min-w-1.5 first:rounded-s-lg last:rounded-e-lg"
							style:width={`${share(layer.bytes, report.totalBytes) * 100}%`}
							style:background={CATEGORY_COLORS[layer.category]}
						></span>
					{/each}
				</div>
				<ul
					class="m-0 grid list-none grid-cols-2 gap-x-4 gap-y-3 p-0 sm:grid-cols-3 lg:grid-cols-4"
				>
					{#each layers as layer (layer.category)}
						<li data-category={layer.category}>
							<span class="flex items-center gap-2 text-sm text-muted-foreground">
								<span
									class="size-2.5 rounded-sm"
									style:background={CATEGORY_COLORS[layer.category]}
									aria-hidden="true"
								></span>
								{CATEGORY_LABELS[layer.category]()}
							</span>
							<span class="block text-lg font-bold tabular-nums">
								{size(layer.bytes)}
							</span>
							<span class="block text-sm text-muted-foreground tabular-nums">
								{m.stp_files_count({ count: layer.files })}, {percent(
									layer.bytes,
									report.totalBytes
								)}
							</span>
						</li>
					{/each}
				</ul>
				{#if report.space.kind === 'personal' && trashBytes > 0}
					<p class="text-sm text-muted-foreground" data-trash-note>
						{m.stp_trash_note({ size: size(trashBytes) })}
						<a class="font-semibold text-primary-ink" href={resolve('/(app)/trash')}>
							{m.stp_trash_open()}
						</a>
					</p>
				{/if}
				{#if history}
					<div
						class="flex flex-col gap-0.5 text-sm text-muted-foreground"
						data-history-usage
					>
						<p>
							{history.versions === null
								? m.stp_hist_bytes({ size: size(history.bytes) })
								: m.stp_hist_used({
										size: size(history.bytes),
										versions: m.stp_hist_versions({ count: history.versions })
									})}
						</p>
						{#if history.capBytes !== null}
							<p data-history-cap>
								{m.stp_hist_cap({ cap: size(history.capBytes) })}
							</p>
						{/if}
						{#if history.shared}
							<p data-history-shared>
								{m.stp_hist_shared({
									size: size(history.shared.bytes),
									max: size(history.shared.maxBytes)
								})}
							</p>
						{/if}
						{#if history.floor !== null}
							<p data-history-floor>
								{m.stp_hist_floor({
									date: formatExactDate(new Date(history.floor * 1000), locale)
								})}
							</p>
						{/if}
					</div>
				{/if}
			</section>

			<section aria-labelledby="stp-ext" class="flex flex-col gap-2 border-t pt-6">
				<div class="flex flex-wrap items-baseline gap-x-3 md:px-2.5">
					<h2 id="stp-ext" class="text-base font-bold">{m.stp_ext_title()}</h2>
					<p class="text-sm text-muted-foreground">{m.stp_ext_hint()}</p>
				</div>
				<StorageExtensions
					extensions={report.extensions}
					selected={extension}
					onselect={(e) => (extension = e)}
				/>
			</section>

			<section aria-labelledby="stp-folders" class="flex flex-col gap-2 border-t pt-6">
				<div class="flex flex-wrap items-baseline gap-x-3 md:px-2.5">
					<h2 id="stp-folders" class="text-base font-bold">{m.stp_folders_title()}</h2>
					<p class="text-sm text-muted-foreground">{m.stp_folders_hint()}</p>
				</div>
				<StorageFolders
					{report}
					folder={store.folder}
					status={store.folderStatus}
					ongo={(id) => void store.goTo(id)}
					ontrash={(file) => void trashFromPage(store, [file.id])}
				/>
			</section>

			<section aria-labelledby="stp-files" class="flex flex-col gap-2 border-t pt-6">
				<div class="flex flex-wrap items-center gap-x-3 gap-y-1 md:px-2.5">
					<h2 id="stp-files" class="text-base font-bold">{m.stp_files_title()}</h2>
					{#if extension !== null}
						<span class="flex items-center gap-2 text-sm" data-filter>
							<span
								class="rounded-full bg-primary-soft px-2.5 py-0.5 font-medium text-primary-ink"
							>
								{m.stp_filtered({ extension: extensionName(extension) })}
							</span>
							<Button
								variant="link"
								size="sm"
								class="px-0"
								onclick={() => (extension = null)}
							>
								{m.stp_filter_clear()}
							</Button>
						</span>
					{/if}
				</div>
				{#if biggest.length === 0}
					<p class="px-2.5 py-3 text-sm text-muted-foreground">
						{m.stp_filtered_empty()}
					</p>
				{:else}
					<StorageFileTable
						files={biggest}
						label={m.stp_files_list()}
						ontrash={(file) => void trashFromPage(store, [file.id])}
					/>
				{/if}
			</section>

			<section aria-labelledby="stp-room" class="flex flex-col gap-6 border-t pt-6">
				<div class="flex flex-col gap-0.5 md:px-2.5">
					<h2 id="stp-room" class="text-base font-bold">{m.stp_room_title()}</h2>
					<p class="text-sm text-muted-foreground">{m.stp_room_hint()}</p>
				</div>

				<section aria-labelledby="stp-dup" class="flex flex-col gap-3">
					<h3 id="stp-dup" class="font-semibold md:px-2.5">{m.stp_dup_title()}</h3>
					<StorageDuplicates
						{store}
						ontrash={(group) => void store.trashPicked(group).then(tellTrashed)}
					/>
				</section>

				<section aria-labelledby="stp-old" class="flex flex-col gap-2">
					<div class="flex flex-wrap items-center gap-x-4 gap-y-2 md:px-2.5">
						<h3 id="stp-old" class="font-semibold">{m.stp_old_title()}</h3>
						<div
							role="group"
							aria-label={m.stp_old_age()}
							class="flex items-center gap-1 rounded-lg bg-secondary p-0.5"
						>
							<span class="px-2 text-sm text-muted-foreground max-sm:sr-only">
								{m.stp_old_age()}
							</span>
							{#each STORAGE_AGES as age (age)}
								<button
									type="button"
									aria-pressed={store.olderThan === age}
									class={[
										'h-8 cursor-pointer rounded-md px-3 text-sm font-semibold pointer-coarse:h-10',
										store.olderThan === age
											? 'bg-card text-primary-ink shadow-sm'
											: 'text-muted-foreground hover:text-foreground'
									]}
									onclick={() => void store.setOlderThan(age)}
								>
									{AGE_LABELS[age]()}
								</button>
							{/each}
						</div>
					</div>
					<p class="text-sm text-muted-foreground md:px-2.5" data-old-summary>
						{#if report.old.files === 0}
							{m.stp_old_none()}
						{:else}
							{m.stp_old_summary({
								files: m.stp_files_count({ count: report.old.files }),
								size: size(report.old.bytes)
							})}
						{/if}
					</p>
					{#if report.old.biggest.length > 0}
						<StorageFileTable
							files={report.old.biggest}
							label={m.stp_old_title()}
							ontrash={(file) => void trashFromPage(store, [file.id])}
						/>
					{/if}
				</section>
			</section>
		{/if}
	</div>
</section>
