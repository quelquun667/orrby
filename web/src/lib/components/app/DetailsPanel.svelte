<script lang="ts">
	import FilesIcon from '@lucide/svelte/icons/files';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import { files } from '#lib/files/explorer.svelte.ts';
	import {
		details_label,
		details_none_hint,
		details_none_title,
		selection_count
	} from '#lib/paraglide/messages.js';
	import DetailsBody from './DetailsBody.svelte';

	/* The details of the selected file, on the right of the list (desktop). */
	// The one row picked and on screen (a row the search hides has no details).
	const only = $derived(files.targets.length === 1 ? files.targets[0] : null);
</script>

<aside
	aria-label={details_label()}
	class="flex w-80 shrink-0 flex-col gap-3.5 overflow-y-auto border-s p-5 max-md:hidden"
>
	{#if files.multiple}
		<div
			role="status"
			class="flex flex-1 flex-col items-center justify-center gap-2 text-center text-muted-foreground"
		>
			<span class="grid size-26 place-items-center rounded-xl bg-secondary">
				<FilesIcon class="size-12" strokeWidth={1.5} aria-hidden="true" />
			</span>
			<strong class="text-foreground">
				{selection_count({ count: files.targets.length })}
			</strong>
		</div>
	{:else if only}
		{#key only.id}
			<div class="ui-enter">
				<DetailsBody entry={only} headingId="details-name" />
			</div>
		{/key}
	{:else}
		<div
			class="flex flex-1 flex-col items-center justify-center gap-2 text-center text-muted-foreground"
		>
			<span class="grid size-26 place-items-center rounded-xl bg-secondary">
				<FolderIcon class="size-12" strokeWidth={1.5} aria-hidden="true" />
			</span>
			<strong class="text-foreground">{details_none_title()}</strong>
			<span>{details_none_hint()}</span>
		</div>
	{/if}
</aside>
