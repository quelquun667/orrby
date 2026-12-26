<script lang="ts">
	import CopyIcon from '@lucide/svelte/icons/copy';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import type { DuplicateGroup, PlacedNode } from '#lib/api/types.ts';
	import FileIcon from '#lib/components/app/FileIcon.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { canChange } from '#lib/files/explorer.svelte.ts';
	import { fromNode } from '#lib/files/model.ts';
	import { openFileHref } from '#lib/files/nav.ts';
	import { spaces } from '#lib/files/spaces.svelte.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { canPick, groupKey } from '#lib/storage/page-model.ts';
	import type { StoragePageStore } from '#lib/storage/page.svelte.ts';

	/*
	 * Files that hold the same content. Each copy has a box: the ones ticked
	 * go to the trash, and "Keep this one" ticks all the others. The last copy
	 * of a group that is not ticked cannot be ticked, so a group never loses
	 * everything in one click.
	 */
	let {
		store,
		ontrash
	}: {
		store: StoragePageStore;
		ontrash: (group: DuplicateGroup) => void;
	} = $props();

	const locale = $derived(getLocale());
	const size = (bytes: number) => formatBytes(bytes, locale);
	const date = (iso: string) =>
		new Intl.DateTimeFormat(locale, { dateStyle: 'medium' }).format(new Date(iso));
	const where = (file: PlacedNode) =>
		[
			file.spaceKind === 'personal' ? m.nav_my_files() : file.spaceName,
			...file.path.map((p) => p.name)
		].join(' / ');
	const mayTrash = (file: PlacedNode) => {
		const space = spaces.list.find((s) => s.id === file.spaceId);
		return space !== undefined && canChange(space.access, space.kind, space);
	};
</script>

<!-- The addresses come from the explorer's helpers, which resolve them. -->
<!-- eslint-disable svelte/no-navigation-without-resolve -->
{#if store.duplicatesStatus === 'loading'}
	<div role="status" aria-busy="true" class="flex flex-col gap-2">
		<span class="sr-only">{m.stp_loading()}</span>
		<Skeleton class="h-16 w-full rounded-lg" />
		<Skeleton class="h-16 w-full rounded-lg" />
	</div>
{:else if store.duplicatesStatus === 'error'}
	<p role="alert" class="text-sm text-destructive">{m.stp_dup_error()}</p>
{:else}
	{#if store.groups.length === 0}
		<p class="text-sm text-muted-foreground">{m.stp_dup_none()}</p>
	{:else}
		<p class="text-sm text-muted-foreground" data-dup-summary>
			{m.stp_dup_summary({ size: size(store.wastedBytes) })}
		</p>
	{/if}
	{#if store.hashing > 0}
		<p role="status" class="text-sm text-muted-foreground" data-dup-hashing>
			{m.stp_dup_hashing({ count: store.hashing })}
		</p>
	{/if}
	<ul class="m-0 flex list-none flex-col gap-3 p-0">
		{#each store.groups as group (groupKey(group))}
			{const picked = $derived(store.pickedIn(group))}
			{const first = $derived(group.copies[0])}
			<li class="rounded-lg border bg-card" data-group={groupKey(group)}>
				<div class="flex flex-wrap items-center gap-x-3 gap-y-1 border-b px-3 py-2.5">
					<CopyIcon class="size-4 text-muted-foreground" aria-hidden="true" />
					<span
						class="min-w-0 flex-1 truncate font-semibold max-sm:basis-[calc(100%-2rem)] max-sm:break-words max-sm:whitespace-normal"
						title={first.name}
					>
						{m.stp_dup_group({ name: first.name, size: size(group.size) })}
					</span>
					<span class="text-sm text-muted-foreground">
						{m.stp_dup_copies({ count: group.copies.length })}, {m.stp_dup_wasted({
							size: size(group.wastedBytes)
						})}
					</span>
				</div>
				<ul class="m-0 flex list-none flex-col p-0">
					{#each group.copies as copy (copy.id)}
						{const entry = $derived(fromNode(copy))}
						{const allowed = $derived(
							mayTrash(copy) && canPick(group, picked, copy.id)
						)}
						<li
							class="flex items-center gap-3 px-3 py-2 not-last:border-b"
							data-copy={copy.id}
						>
							<input
								type="checkbox"
								class="size-5 shrink-0 accent-primary disabled:opacity-40"
								checked={picked.includes(copy.id)}
								disabled={!allowed && !picked.includes(copy.id)}
								aria-label={`${m.stp_dup_pick()}, ${where(copy)} / ${copy.name}`}
								title={!picked.includes(copy.id) && !allowed && mayTrash(copy)
									? m.stp_dup_last()
									: undefined}
								onchange={() => store.togglePick(group, copy.id)}
							/>
							<FileIcon
								kind={entry.kind}
								class="size-8 shrink-0 rounded-md max-sm:hidden"
								iconClass="size-[18px]"
							/>
							<span class="flex min-w-0 flex-1 flex-col">
								<a
									href={openFileHref(
										{ id: copy.spaceId, kind: copy.spaceKind },
										copy
									)}
									class="truncate font-medium text-foreground no-underline hover:underline"
									title={m.stp_action_open_named({ name: copy.name })}
								>
									{copy.name}
								</a>
								<span
									class="truncate text-sm text-muted-foreground max-sm:whitespace-normal"
								>
									{where(copy)} · {date(copy.modifiedAt)}
								</span>
							</span>
							<Button
								variant="secondary"
								size="sm"
								disabled={!mayTrash(copy)}
								onclick={() => store.keep(group, copy.id)}
							>
								{m.stp_dup_keep()}
							</Button>
						</li>
					{/each}
				</ul>
				{#if picked.length > 0}
					<div class="flex justify-end border-t px-3 py-2.5">
						<Button variant="destructive" size="sm" onclick={() => ontrash(group)}>
							<Trash2Icon aria-hidden="true" />
							{m.stp_dup_trash({ count: picked.length })}
						</Button>
					</div>
				{/if}
			</li>
		{/each}
	</ul>
	{#if store.nextCursor !== null}
		<div class="flex">
			<Button
				variant="secondary"
				disabled={store.loadingMoreGroups}
				onclick={() => void store.moreGroups()}
			>
				{m.stp_dup_more()}
			</Button>
		</div>
	{/if}
{/if}
<!-- eslint-enable svelte/no-navigation-without-resolve -->
