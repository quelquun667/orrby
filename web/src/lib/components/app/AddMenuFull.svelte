<script lang="ts">
	import FolderPlusIcon from '@lucide/svelte/icons/folder-plus';
	import FolderUpIcon from '@lucide/svelte/icons/folder-up';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import UploadIcon from '@lucide/svelte/icons/upload';
	import { onMount } from 'svelte';
	import * as DropdownMenu from '#lib/components/ui/dropdown-menu/index.ts';
	import { pickFiles, pickFolder, startCreateFolder } from '#lib/files/actions-gate.ts';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import {
		action_add,
		action_new_folder,
		action_send_files,
		action_send_folder
	} from '#lib/paraglide/messages.js';

	/*
	 * The menu itself, loaded after the first screen (AddMenu.svelte shows the
	 * button until then). `openOnMount`: the button was pressed before this code
	 * was there, so the menu opens as soon as it is.
	 */
	let { openOnMount = false }: { openOnMount?: boolean } = $props();

	let open = $state(false);
	onMount(() => {
		if (openOnMount) open = true;
	});
</script>

<DropdownMenu.Root bind:open>
	<DropdownMenu.Trigger
		aria-label={action_add()}
		class="fixed right-4 bottom-5 z-30 grid size-14 cursor-pointer place-items-center rounded-xl bg-primary text-primary-foreground shadow-overlay transition-transform duration-(--duration-base) ease-spring active:scale-[0.94] motion-reduce:transition-none data-[state=open]:[&_svg]:rotate-45"
	>
		<PlusIcon
			class="size-[26px] transition-transform duration-(--duration-base) ease-out motion-reduce:transition-none"
			strokeWidth={2}
			aria-hidden="true"
		/>
	</DropdownMenu.Trigger>
	<DropdownMenu.Content side="top" align="end" sideOffset={12} class="w-60 rounded-xl p-1.5">
		<DropdownMenu.Item class="min-h-12 px-3 font-semibold" onSelect={pickFiles}>
			<UploadIcon class="text-primary-ink" aria-hidden="true" />
			{action_send_files()}
		</DropdownMenu.Item>
		<DropdownMenu.Item class="min-h-12 px-3 font-semibold" onSelect={pickFolder}>
			<FolderUpIcon class="text-primary-ink" aria-hidden="true" />
			{action_send_folder()}
		</DropdownMenu.Item>
		{#if explorer.mayChange}
			<DropdownMenu.Item class="min-h-12 px-3 font-semibold" onSelect={startCreateFolder}>
				<FolderPlusIcon class="text-primary-ink" aria-hidden="true" />
				{action_new_folder()}
			</DropdownMenu.Item>
		{/if}
	</DropdownMenu.Content>
</DropdownMenu.Root>
