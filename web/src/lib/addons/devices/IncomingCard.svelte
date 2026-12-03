<script lang="ts">
	import DownloadIcon from '@lucide/svelte/icons/download';
	import FileIcon from '@lucide/svelte/icons/file';
	import FolderInputIcon from '@lucide/svelte/icons/folder-input';
	import { toast } from 'svelte-sonner';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import {
		action_download,
		addon_devices_already_downloaded,
		addon_devices_decline,
		addon_devices_decline_failed,
		addon_devices_incoming_from,
		addon_devices_later,
		addon_devices_later_label,
		addon_devices_preview_alt,
		addon_devices_save_to
	} from '#lib/paraglide/messages.js';
	import type { DevicesStore } from './store.svelte.ts';
	import { expiryText } from './texts.ts';
	import type { Send } from './types';

	/*
	 * A file that was sent to this device: its name, size, preview (a picture),
	 * where it comes from and when it is deleted, with what to do about it.
	 * `onlater` is given by the notification (it can be put off); the Devices
	 * dialog lists the same cards without it.
	 */
	let { send, store, onlater }: { send: Send; store: DevicesStore; onlater?: () => void } =
		$props();

	let busy = $state(false);
	let broken = $state(false);

	async function decline(): Promise<void> {
		if (busy) return;
		busy = true;
		try {
			await store.decline(send);
		} catch {
			toast.error(addon_devices_decline_failed({ name: send.name }));
		} finally {
			busy = false;
		}
	}
</script>

<div class="flex items-start gap-3">
	{#if send.hasPreview && !broken}
		<img
			src={store.api.sendPreviewUrl(send.id)}
			alt={addon_devices_preview_alt({ name: send.name })}
			class="size-14 shrink-0 rounded-md border bg-muted object-cover"
			loading="lazy"
			onerror={() => (broken = true)}
		/>
	{:else}
		<span
			class="grid size-14 shrink-0 place-items-center rounded-md bg-muted text-muted-foreground"
			aria-hidden="true"
		>
			<FileIcon class="size-6" />
		</span>
	{/if}
	<div class="grid min-w-0 flex-1 gap-0.5">
		<p class="truncate font-semibold" title={send.name}>{send.name}</p>
		<p class="text-sm text-muted-foreground">
			{formatBytes(send.size, getLocale())} · {addon_devices_incoming_from({
				device: send.from.name
			})}
		</p>
		<p class="text-xs text-muted-foreground">
			{expiryText(send.expiresAt, store.now)}{send.state === 'downloaded'
				? ` · ${addon_devices_already_downloaded()}`
				: ''}
		</p>
	</div>
</div>
<div class="mt-3 flex flex-wrap items-center gap-2">
	<Button type="button" size="sm" disabled={busy} onclick={() => (store.saving = send)}>
		<FolderInputIcon class="size-4" aria-hidden="true" />
		{addon_devices_save_to()}
	</Button>
	<!-- A file to download from the API, not a page of the app. -->
	<!-- eslint-disable svelte/no-navigation-without-resolve -->
	<a
		class={buttonVariants({ variant: 'secondary', size: 'sm' })}
		href={store.api.sendDownloadUrl(send.id)}
		download={send.name}
	>
		<DownloadIcon class="size-4" aria-hidden="true" />
		{action_download()}
	</a>
	<!-- eslint-enable svelte/no-navigation-without-resolve -->
	<Button type="button" size="sm" variant="ghost" disabled={busy} onclick={decline}>
		{addon_devices_decline()}
	</Button>
	{#if onlater}
		<Button
			type="button"
			size="sm"
			variant="ghost"
			class="ms-auto"
			aria-label={addon_devices_later_label({ name: send.name })}
			onclick={onlater}
		>
			{addon_devices_later()}
		</Button>
	{/if}
</div>
