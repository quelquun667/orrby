<script lang="ts">
	import DownloadIcon from '@lucide/svelte/icons/download';
	import ArrowRightLeftIcon from '@lucide/svelte/icons/arrow-right-left';
	import ClipboardPasteIcon from '@lucide/svelte/icons/clipboard-paste';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import ScissorsIcon from '@lucide/svelte/icons/scissors';
	import SendIcon from '@lucide/svelte/icons/send';
	import FolderOpenIcon from '@lucide/svelte/icons/folder-open';
	import InfoIcon from '@lucide/svelte/icons/info';
	import MoveIcon from '@lucide/svelte/icons/folder-input';
	import LinkIcon from '@lucide/svelte/icons/link';
	import ShieldIcon from '@lucide/svelte/icons/shield';
	import { openPermissions } from '#lib/components/access/state.svelte.ts';
	import PencilIcon from '@lucide/svelte/icons/pencil';
	import StarIcon from '@lucide/svelte/icons/star';
	import StarOffIcon from '@lucide/svelte/icons/star-off';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import { canOfferConvert, startConvert } from '#lib/addons/convert/menu.ts';
	import { canOfferSendTo, startSendTo } from '#lib/addons/devices/menu.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import * as ContextMenu from '#lib/components/ui/context-menu/index.ts';
	import { downloadZip, startRename } from '#lib/files/actions-gate.ts';
	import {
		download,
		openEntry,
		showDetails,
		showInFolder,
		startMove,
		toggleFavorite,
		trash
	} from '#lib/files/quick-actions.ts';
	import { explorer, files } from '#lib/files/explorer.svelte.ts';
	import { clipboard } from '#lib/files/clipboard.svelte.ts';
	import { canCopyEntries } from '#lib/files/clipboard.ts';
	import { pasteHere } from '#lib/files/copy.ts';
	import { shortcutHint } from '#lib/files/empty-menu.ts';
	import { canShare, startShare } from '#lib/sharing/state.svelte.ts';
	import type { FileEntry } from '#lib/files/model.ts';
	import {
		action_trash,
		action_details,
		convert_action,
		addon_devices_send_to,
		clip_menu_copy,
		clip_menu_cut,
		clip_menu_paste_here,
		action_download,
		action_move_to,
		action_open,
		action_rename,
		favorites_add,
		favorites_remove,
		favorites_show_in_folder,
		share_action,
		access_action
	} from '#lib/paraglide/messages.js';

	/*
	 * The context menu of a row. The list has one for all its rows (issue
	 * #174): it is drawn only while it is open, for the row it was opened on.
	 */
	let {
		entry,
		onCloseAutoFocus
	}: { entry: FileEntry; onCloseAutoFocus: (event: Event) => void } = $props();

	const isFolder = $derived(entry.kind === 'folder');
	// In a collection (recent files, favorites): the entry can be shown in its folder.
	const place = $derived(explorer.places[entry.id]);
	// Opened on a row of a selection of several: Download and Convert take
	// them all (Download as one zip; a folder is a zip too, issue #230), a row
	// outside the selection, or a file on its own, only itself.
	const picked = $derived(
		files.multiple && files.targets.some((target) => target.id === entry.id)
			? files.targets
			: null
	);
	const together = $derived(picked ? picked.map((target) => target.id) : null);

	function startDownload() {
		if (together) void downloadZip(together);
		else if (isFolder) void downloadZip([entry.id]);
		else download(entry.id);
	}
	// The hint beside Copy and Cut: Ctrl+C, or ⌘C on Apple platforms.
	const platform = typeof navigator === 'undefined' ? '' : navigator.platform;
	// Copy and Cut act on the whole selection when the row is part of it, as Download does.
	const clipEntries = $derived(picked ?? [entry]);
	// A folder the person can write in takes what Orrby's clipboard holds (never from a selection of several rows).
	const pasteable = $derived(
		isFolder && !picked && explorer.mayChange && clipboard.items.length > 0
	);
	// From the Convert component, when it runs and the file is a picture, a video or a sound.
	const convertible = $derived(canOfferConvert(picked ?? [entry], session.addons));
	// From the Devices component, for files only: they wait for another device of the account.
	const sendable = $derived(canOfferSendTo(picked ?? [entry], session.addons));
</script>

<ContextMenu.Content class="min-w-48" {onCloseAutoFocus}>
	<ContextMenu.Item onSelect={() => openEntry(entry)}>
		<FolderOpenIcon aria-hidden="true" />
		{action_open()}
	</ContextMenu.Item>
	<ContextMenu.Item onSelect={startDownload}>
		<DownloadIcon aria-hidden="true" />
		{action_download()}
	</ContextMenu.Item>
	{#if place}
		<ContextMenu.Item onSelect={() => showInFolder(entry)}>
			<FolderOpenIcon aria-hidden="true" />
			{favorites_show_in_folder()}
		</ContextMenu.Item>
	{/if}
	<ContextMenu.Item onSelect={() => void toggleFavorite([entry])}>
		{#if entry.starred}
			<StarOffIcon aria-hidden="true" />
			{favorites_remove()}
		{:else}
			<StarIcon aria-hidden="true" />
			{favorites_add()}
		{/if}
	</ContextMenu.Item>
	{#if explorer.mayChange}
		<ContextMenu.Item onSelect={() => startRename(entry.id)}>
			<PencilIcon aria-hidden="true" />
			{action_rename()}
		</ContextMenu.Item>
		<ContextMenu.Item onSelect={() => startMove(entry.id)}>
			<MoveIcon aria-hidden="true" />
			{action_move_to()}
		</ContextMenu.Item>
	{/if}
	<ContextMenu.Item
		disabled={!canCopyEntries(clipEntries, explorer.access)}
		onSelect={() => clipboard.copy(clipEntries)}
	>
		<CopyIcon aria-hidden="true" />
		{clip_menu_copy()}
		<ContextMenu.Shortcut class="max-md:hidden">
			{shortcutHint('C', platform)}
		</ContextMenu.Shortcut>
	</ContextMenu.Item>
	{#if explorer.mayChange}
		<ContextMenu.Item onSelect={() => clipboard.cut(clipEntries)}>
			<ScissorsIcon aria-hidden="true" />
			{clip_menu_cut()}
			<ContextMenu.Shortcut class="max-md:hidden">
				{shortcutHint('X', platform)}
			</ContextMenu.Shortcut>
		</ContextMenu.Item>
	{/if}
	{#if pasteable}
		<ContextMenu.Item
			onSelect={() =>
				void pasteHere({ spaceId: entry.spaceId, parentId: entry.id, name: entry.name })}
		>
			<ClipboardPasteIcon aria-hidden="true" />
			{clip_menu_paste_here()}
		</ContextMenu.Item>
	{/if}
	{#if convertible && explorer.mayChange}
		<ContextMenu.Item onSelect={() => void startConvert(picked ?? [entry])}>
			<ArrowRightLeftIcon aria-hidden="true" />
			{convert_action()}
		</ContextMenu.Item>
	{/if}
	{#if sendable}
		<ContextMenu.Item onSelect={() => void startSendTo(picked ?? [entry])}>
			<SendIcon aria-hidden="true" />
			{addon_devices_send_to()}
		</ContextMenu.Item>
	{/if}
	{#if canShare() && !picked}
		<ContextMenu.Item onSelect={() => startShare(entry)}>
			<LinkIcon aria-hidden="true" />
			{share_action()}
		</ContextMenu.Item>
	{/if}
	{#if !picked}
		<ContextMenu.Item onSelect={() => openPermissions(entry)}>
			<ShieldIcon aria-hidden="true" />
			{access_action()}
		</ContextMenu.Item>
	{/if}
	<ContextMenu.Item onSelect={() => showDetails(entry.id)}>
		<InfoIcon aria-hidden="true" />
		{action_details()}
	</ContextMenu.Item>
	{#if explorer.mayChange}
		<ContextMenu.Separator />
		<ContextMenu.Item variant="destructive" onSelect={() => void trash(entry.id)}>
			<Trash2Icon aria-hidden="true" />
			{action_trash()}
		</ContextMenu.Item>
	{/if}
</ContextMenu.Content>
