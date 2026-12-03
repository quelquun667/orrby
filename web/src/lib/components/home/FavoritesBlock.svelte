<script lang="ts">
	import FileIcon from '@lucide/svelte/icons/file';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import { resolve } from '$app/paths';
	import { api } from '#lib/api/index.ts';
	import type { FavoriteItem } from '#lib/api/types.ts';
	import { folderHref, openFileHref } from '#lib/files/nav.ts';
	import {
		home_block_favorites,
		home_favorites_all,
		home_favorites_empty,
		home_favorites_error
	} from '#lib/paraglide/messages.js';

	/*
	 * The "Favorites" block (#138): the newest stars, a folder opening in the
	 * explorer and a file in its folder's viewer, and a link to the page with
	 * all of them. It loads its own list, only when it is shown.
	 */
	const SHOWN = 5;

	let items = $state<FavoriteItem[] | null>(null);
	let failed = $state(false);

	$effect(() => {
		let gone = false;
		api.listFavorites().then(
			(r) => {
				if (!gone) items = r.favorites.slice(0, SHOWN);
			},
			() => {
				if (!gone) failed = true;
			}
		);
		return () => {
			gone = true;
		};
	});

	function where(item: FavoriteItem): string {
		return [item.spaceName, ...item.path.map((p) => p.name)].join(' / ');
	}
	function href(item: FavoriteItem): string {
		return item.isDir
			? folderHref(item.id)
			: openFileHref({ id: item.spaceId, kind: item.spaceKind }, item);
	}
</script>

<!-- folderHref and openFileHref resolve the addresses themselves. -->
<!-- eslint-disable svelte/no-navigation-without-resolve -->
<section aria-labelledby="home-favorites" class="flex flex-col gap-3">
	<div class="flex items-baseline gap-2">
		<h2 id="home-favorites" class="flex-1 text-base font-bold">{home_block_favorites()}</h2>
		<a class="text-sm font-semibold text-primary-ink" href={resolve('/(app)/favorites')}>
			{home_favorites_all()}
		</a>
	</div>
	{#if failed}
		<p class="text-sm text-muted-foreground" role="alert">{home_favorites_error()}</p>
	{:else if items && items.length === 0}
		<p class="text-sm text-muted-foreground">{home_favorites_empty()}</p>
	{:else if items}
		<ul class="m-0 flex list-none flex-col gap-1 p-0">
			{#each items as item (item.id)}
				<li class="min-w-0">
					<a
						href={href(item)}
						class="flex min-w-0 items-center gap-3 rounded-lg px-2 py-1.5 text-foreground no-underline hover:bg-muted"
					>
						{#if item.isDir}
							<FolderIcon
								class="size-5 shrink-0 text-primary-ink"
								aria-hidden="true"
							/>
						{:else}
							<FileIcon
								class="size-5 shrink-0 text-muted-foreground"
								aria-hidden="true"
							/>
						{/if}
						<span class="flex min-w-0 flex-col">
							<span class="truncate leading-tight font-semibold">{item.name}</span>
							<span class="truncate text-sm text-muted-foreground">
								{where(item)}
							</span>
						</span>
					</a>
				</li>
			{/each}
		</ul>
	{/if}
</section>
<!-- eslint-enable svelte/no-navigation-without-resolve -->
