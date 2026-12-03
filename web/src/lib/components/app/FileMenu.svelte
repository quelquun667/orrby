<script lang="ts">
	import DownloadIcon from '@lucide/svelte/icons/download';
	import ArrowRightLeftIcon from '@lucide/svelte/icons/arrow-right-left';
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
	import {
		download,
		downloadZip,
		openEntry,
		showDetails,
		showInFolder,
		startMove,
		startRename,
		toggleFavorite,
		trash
	} from '#lib/files/actions.ts';
	import { explorer, files } from '#lib/files/explorer.svelte.ts';
	import { canShare, startShare } from '#lib/sharing/state.svelte.ts';
	import type { FileEntry } from '#lib/files/model.ts';
	import {
		action_trash,
		action_details,
		convert_action,
		addon_devices_send_to,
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
