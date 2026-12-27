<script lang="ts">
	import ClipboardPasteIcon from '@lucide/svelte/icons/clipboard-paste';
	import FolderPlusIcon from '@lucide/svelte/icons/folder-plus';
	import FolderUpIcon from '@lucide/svelte/icons/folder-up';
	import ListChecksIcon from '@lucide/svelte/icons/list-checks';
	import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
	import UploadIcon from '@lucide/svelte/icons/upload';
	import { pickFiles, pickFolder, startCreateFolder } from '#lib/files/actions-gate.ts';
	import { clipboard } from '#lib/files/clipboard.svelte.ts';
	import { pasteHere } from '#lib/files/copy.ts';
	import { emptyMenuItems } from '#lib/files/empty-menu.ts';
	import { explorer, files } from '#lib/files/explorer.svelte.ts';
	import * as ContextMenu from '#lib/components/ui/context-menu/index.ts';
	import {
		action_new_folder,
		action_send_files,
		action_send_folder,
		clip_menu_paste,
		clip_menu_refresh,
		clip_menu_select_all
	} from '#lib/paraglide/messages.js';

	/*
	 * The context menu of the empty part of the list (#98): a right click
	 * anywhere in the list that is not a row. The list draws it only while it
	 * is open (FileList.svelte), as it does the menu of a row.
	 */
	let {
		onCloseAutoFocus,
		onClose
	}: { onCloseAutoFocus: (event: Event) => void; onClose: () => void } = $props();

	let content = $state<HTMLElement | null>(null);

	/** Like the menu opened from the keyboard: the focus enters on its first entry. */
	function onOpenAutoFocus(event: Event) {
		const first = content?.querySelector<HTMLElement>(
			'[role="menuitem"]:not([data-disabled]):not([aria-disabled="true"])'
		);
		if (!first) return;
		event.preventDefault();
		first.focus();
	}

	/** Tab closes the menu, and the focus goes back where it was (onCloseAutoFocus). */
	function onkeydown(event: KeyboardEvent) {
		if (event.key !== 'Tab') return;
		event.preventDefault();
		onClose();
	}

	const items = $derived(
		emptyMenuItems(
			explorer.collection === null ? 'folder' : 'collection',
			explorer.mayChange,
			clipboard.items.length,
			explorer.mayUpload
		)
	);

	function paste() {
		const target = explorer.target;
		if (!target) return;
		void pasteHere({ ...target, name: explorer.title });
	}
</script>

<ContextMenu.Content
	bind:ref={content}
	class="min-w-48"
	{onCloseAutoFocus}
	{onOpenAutoFocus}
	{onkeydown}
>
	{#each items as item, index (`${item.key}${index}`)}
		{#if item.key === 'separator'}
			<ContextMenu.Separator />
		{:else if item.key === 'new-folder'}
			<ContextMenu.Item onSelect={startCreateFolder}>
				<FolderPlusIcon aria-hidden="true" />
				{action_new_folder()}
			</ContextMenu.Item>
		{:else if item.key === 'send-files'}
			<ContextMenu.Item onSelect={pickFiles}>
				<UploadIcon aria-hidden="true" />
				{action_send_files()}
			</ContextMenu.Item>
		{:else if item.key === 'send-folder'}
			<ContextMenu.Item onSelect={pickFolder}>
				<FolderUpIcon aria-hidden="true" />
				{action_send_folder()}
			</ContextMenu.Item>
		{:else if item.key === 'paste'}
			<ContextMenu.Item disabled={item.disabled} onSelect={paste}>
				<ClipboardPasteIcon aria-hidden="true" />
				{clip_menu_paste()}
			</ContextMenu.Item>
		{:else if item.key === 'select-all'}
			<ContextMenu.Item onSelect={() => files.selectAll()}>
				<ListChecksIcon aria-hidden="true" />
				{clip_menu_select_all()}
			</ContextMenu.Item>
		{:else if item.key === 'refresh'}
			<ContextMenu.Item onSelect={() => void explorer.reload()}>
				<RefreshCwIcon aria-hidden="true" />
				{clip_menu_refresh()}
			</ContextMenu.Item>
		{/if}
	{/each}
</ContextMenu.Content>
