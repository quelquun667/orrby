<script lang="ts">
	import FolderSearchIcon from '@lucide/svelte/icons/folder-search';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import type { PlacedNode } from '#lib/api/types.ts';
	import FileIcon from '#lib/components/app/FileIcon.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { canChange } from '#lib/files/explorer.svelte.ts';
	import { fromNode } from '#lib/files/model.ts';
	import { openFileHref, placeHref } from '#lib/files/nav.ts';
	import { spaces } from '#lib/files/spaces.svelte.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * A list of files with where they are, their size and date, and what can
	 * be done: open (the file shows in its folder, in the viewer), show the
	 * folder, move to the trash. The first rows only, then "show the other N".
	 * Used by the biggest files and the old files.
	 */
	let {
		files,
		label,
		limit = 10,
		ontrash
	}: {
		files: PlacedNode[];
		label: string;
		limit?: number;
		ontrash: (file: PlacedNode) => void;
	} = $props();

	let expanded = $state(false);
	const shown = $derived(expanded ? files : files.slice(0, limit));
	const locale = $derived(getLocale());

	const date = (iso: string) =>
		new Intl.DateTimeFormat(locale, { dateStyle: 'medium' }).format(new Date(iso));
	const where = (file: PlacedNode) =>
		[
			file.spaceKind === 'personal' ? m.nav_my_files() : file.spaceName,
			...file.path.map((p) => p.name)
		].join(' / ');
	const spaceOf = (file: PlacedNode) => spaces.list.find((s) => s.id === file.spaceId);
	const mayTrash = (file: PlacedNode) => {
		const space = spaceOf(file);
		return space !== undefined && canChange(space.access, space.kind, space);
	};
</script>

<!-- The addresses come from the explorer's helpers, which resolve them. -->
<!-- eslint-disable svelte/no-navigation-without-resolve -->
<table aria-label={label} class="w-full border-separate border-spacing-y-0.5">
	<thead class="max-md:sr-only">
		<tr class="h-8 text-sm text-muted-foreground">
			<th scope="col" class="px-2.5 text-start font-medium">{m.col_name()}</th>
			<th scope="col" class="px-2 text-start font-medium">{m.stp_col_folder()}</th>
			<th scope="col" class="px-2 text-end font-medium">{m.col_size()}</th>
			<th scope="col" class="px-2 text-end font-medium">{m.col_modified()}</th>
			<td class="w-px"></td>
		</tr>
	</thead>
	<tbody>
		{#each shown as file (file.id)}
			{const entry = $derived(fromNode(file))}
			{const space = $derived({ id: file.spaceId, kind: file.spaceKind })}
			<tr class="group h-14 hover:bg-accent md:h-12" data-file-id={file.id}>
				<th scope="row" class="min-w-0 rounded-s-md px-2.5 text-start font-normal">
					<span class="flex min-w-0 items-center gap-3">
						<FileIcon
							kind={entry.kind}
							class="size-10 rounded-lg md:size-8 md:rounded-md"
							iconClass="size-5 md:size-[18px]"
						/>
						<span class="flex min-w-0 flex-col">
							<a
								href={openFileHref(space, file)}
								title={m.stp_action_open_named({ name: file.name })}
								class="max-w-[28ch] truncate font-medium text-foreground no-underline hover:underline md:max-w-[40ch]"
							>
								{file.name}
							</a>
							<span class="truncate text-sm text-muted-foreground md:hidden">
								{where(file)}
							</span>
						</span>
					</span>
				</th>
				<td class="max-w-0 truncate px-2 text-sm text-muted-foreground max-md:hidden">
					{where(file)}
				</td>
				<td class="px-2 text-end text-sm whitespace-nowrap tabular-nums">
					{formatBytes(file.size, locale)}
				</td>
				<td
					class="px-2 text-end text-sm whitespace-nowrap text-muted-foreground tabular-nums max-md:hidden"
				>
					{date(file.modifiedAt)}
				</td>
				<td class="rounded-e-md px-2 whitespace-nowrap">
					<span class="flex justify-end gap-0.5">
						<Button
							variant="ghost"
							size="icon"
							href={placeHref(space, file.parentId)}
							aria-label={m.stp_action_show()}
							title={m.stp_action_show()}
						>
							<FolderSearchIcon aria-hidden="true" />
						</Button>
						{#if mayTrash(file)}
							<Button
								variant="ghost"
								size="icon"
								class="text-destructive"
								aria-label={m.stp_action_trash_named({ name: file.name })}
								title={m.action_trash()}
								onclick={() => ontrash(file)}
							>
								<Trash2Icon aria-hidden="true" />
							</Button>
						{/if}
					</span>
				</td>
			</tr>
		{/each}
	</tbody>
</table>
<!-- eslint-enable svelte/no-navigation-without-resolve -->
{#if files.length > limit}
	<div class="mt-1 flex md:px-2.5">
		<Button variant="link" class="px-0" onclick={() => (expanded = !expanded)}>
			{expanded ? m.stp_show_less() : m.stp_show_more({ count: files.length - limit })}
		</Button>
	</div>
{/if}
