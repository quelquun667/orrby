<script lang="ts">
	import { onMount } from 'svelte';
	import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
	import FolderUpIcon from '@lucide/svelte/icons/folder-up';
	import UploadIcon from '@lucide/svelte/icons/upload';
	import { buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as DropdownMenu from '#lib/components/ui/dropdown-menu/index.ts';
	import { pickFilesTo, pickFolderTo } from '#lib/files/actions-gate.ts';
	import {
		action_send_files,
		action_send_folder,
		action_send_more
	} from '#lib/paraglide/messages.js';
	import type { UploadTarget } from '#lib/upload/index.ts';

	/*
	 * The menu itself, loaded after the first screen (SendMenu.svelte shows the
	 * button until then). `openOnMount`: the button was pressed before this code
	 * was there, so the menu opens as soon as it is.
	 */
	let {
		target,
		disabled = false,
		describedby,
		class: className = '',
		openOnMount = false
	}: {
		target?: UploadTarget | null;
		disabled?: boolean;
		describedby?: string;
		class?: string;
		openOnMount?: boolean;
	} = $props();

	let open = $state(false);
	onMount(() => {
		if (openOnMount) open = true;
	});
</script>

<DropdownMenu.Root bind:open>
	<DropdownMenu.Trigger
		{disabled}
		aria-label={action_send_more()}
		aria-describedby={disabled ? describedby : undefined}
		class={buttonVariants({ variant: 'secondary', size: 'icon' }) + ' ' + className}
	>
		<ChevronDownIcon class="size-[18px]" aria-hidden="true" />
	</DropdownMenu.Trigger>
	<DropdownMenu.Content align="end" class="w-60 rounded-xl p-1.5">
		<DropdownMenu.Item class="min-h-11 px-3 font-semibold" onSelect={() => pickFilesTo(target)}>
			<UploadIcon class="text-primary-ink" aria-hidden="true" />
			{action_send_files()}
		</DropdownMenu.Item>
		<DropdownMenu.Item
			class="min-h-11 px-3 font-semibold"
			onSelect={() => pickFolderTo(target)}
		>
			<FolderUpIcon class="text-primary-ink" aria-hidden="true" />
			{action_send_folder()}
		</DropdownMenu.Item>
	</DropdownMenu.Content>
</DropdownMenu.Root>
