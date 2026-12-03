<script lang="ts">
	import FileThumb from '#lib/components/app/FileThumb.svelte';
	import type { RecentFile } from '#lib/api/types.ts';
	import { fromNode } from '#lib/files/model.ts';
	import { openFileHref } from '#lib/files/nav.ts';
	import { formatRelativeTime } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import {
		home_modified,
		home_recent_empty,
		home_recent_title
	} from '#lib/paraglide/messages.js';

	/*
	 * The newest files the person may open, as cards with their thumbnail.
	 * A card opens the file's folder with the file in the viewer.
	 */
	let { files, now }: { files: RecentFile[]; now: Date } = $props();

	function where(file: RecentFile): string {
		return [file.spaceName, ...file.path.map((p) => p.name)].join(' / ');
	}
</script>

<!-- openFileHref resolves the addresses itself. -->
<!-- eslint-disable svelte/no-navigation-without-resolve -->
<section aria-labelledby="home-recent" class="@container flex flex-col gap-3">
	<h2 id="home-recent" class="text-base font-bold">{home_recent_title()}</h2>
	{#if files.length === 0}
		<p class="text-sm text-muted-foreground">{home_recent_empty()}</p>
	{:else}
		<ul class="m-0 grid list-none grid-cols-2 gap-3 p-0 @lg:grid-cols-3 @3xl:grid-cols-6">
			{#each files as file (file.id)}
				<li class="min-w-0">
					<a
						href={openFileHref({ id: file.spaceId, kind: file.spaceKind }, file)}
						title={`${file.name}\n${where(file)}`}
						class="flex flex-col overflow-hidden rounded-xl border bg-card text-foreground no-underline transition-[box-shadow,border-color,transform] duration-(--duration-base) ease-out hover:-translate-y-0.5 hover:shadow-overlay motion-reduce:transition-[box-shadow,border-color] motion-reduce:hover:translate-y-0"
					>
						<FileThumb entry={fromNode(file)} class="h-[100px] bg-muted" />
						<span class="flex min-w-0 flex-col gap-0.5 px-3 pt-2 pb-2.5">
							<span class="truncate leading-tight font-semibold">{file.name}</span>
							<span class="truncate text-sm text-muted-foreground">
								{home_modified({
									when: formatRelativeTime(
										new Date(file.modifiedAt),
										now,
										getLocale()
									)
								})}
							</span>
						</span>
					</a>
				</li>
			{/each}
		</ul>
	{/if}
</section>
<!-- eslint-enable svelte/no-navigation-without-resolve -->
