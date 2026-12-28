<script lang="ts">
	import FolderOpenIcon from '@lucide/svelte/icons/folder-open';
	import ClockIcon from '@lucide/svelte/icons/clock';
	import SearchXIcon from '@lucide/svelte/icons/search-x';
	import StarIcon from '@lucide/svelte/icons/star';
	import UploadIcon from '@lucide/svelte/icons/upload';
	import { Button } from '#lib/components/ui/button/index.ts';
	import FolderPlusIcon from '@lucide/svelte/icons/folder-plus';
	import FolderUpIcon from '@lucide/svelte/icons/folder-up';
	import { pickFiles, pickFolder, startCreateFolder } from '#lib/files/actions-gate.ts';
	import { explorer, files } from '#lib/files/explorer.svelte.ts';
	import {
		action_new_folder,
		action_send,
		action_send_folder,
		empty_folder_hint,
		empty_folder_hint_readonly,
		empty_folder_title,
		empty_search_hint,
		empty_search_title,
		favorites_empty_text,
		favorites_empty_title,
		recent_empty_text,
		recent_empty_title,
		search_clear
	} from '#lib/paraglide/messages.js';

	/* The folder is empty (an icon, one sentence, one action) or the search found nothing. */
	let { searching }: { searching: boolean } = $props();
</script>

<div role="status" class="flex flex-col items-center gap-2.5 px-6 pt-14 text-center md:pt-18">
	<span class="grid size-14 place-items-center rounded-full bg-secondary text-muted-foreground">
		{#if searching}
			<SearchXIcon class="size-6" aria-hidden="true" />
		{:else if explorer.collection === 'recent'}
			<ClockIcon class="size-6" aria-hidden="true" />
		{:else if explorer.collection === 'favorites'}
			<StarIcon class="size-6" aria-hidden="true" />
		{:else}
			<FolderOpenIcon class="size-6" aria-hidden="true" />
		{/if}
	</span>
	<h2 class="mt-1.5 text-lg font-bold">
		{searching
			? empty_search_title({ query: files.query.trim() })
			: explorer.collection === 'recent'
				? recent_empty_title()
				: explorer.collection === 'favorites'
					? favorites_empty_title()
					: empty_folder_title()}
	</h2>
	<p class="text-muted-foreground">
		{searching
			? empty_search_hint()
			: explorer.collection === 'recent'
				? recent_empty_text()
				: explorer.collection === 'favorites'
					? favorites_empty_text()
					: explorer.mayUpload
						? empty_folder_hint()
						: empty_folder_hint_readonly()}
	</p>
	{#if searching}
		<Button variant="secondary" class="mt-2 max-md:h-12" onclick={() => (files.query = '')}>
			{search_clear()}
		</Button>
	{:else if explorer.mayUpload || explorer.mayChange}
		<div class="mt-2 flex flex-wrap justify-center gap-2">
			{#if explorer.mayUpload}
				<Button class="max-md:h-12" onclick={pickFiles}>
					<UploadIcon aria-hidden="true" />
					{action_send()}
				</Button>
				<Button variant="secondary" class="max-md:h-12" onclick={pickFolder}>
					<FolderUpIcon aria-hidden="true" />
					{action_send_folder()}
				</Button>
			{/if}
			{#if explorer.mayChange}
				<Button variant="secondary" class="max-md:h-12" onclick={startCreateFolder}>
					<FolderPlusIcon aria-hidden="true" />
					{action_new_folder()}
				</Button>
			{/if}
		</div>
	{/if}
</div>
