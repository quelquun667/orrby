<script lang="ts">
	import { toast } from 'svelte-sonner';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { formatRelativeTime } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { sentText } from './texts.ts';
	import type { Device } from './types.ts';
	import type { DevicesStore } from './store.svelte.ts';

	/*
	 * "Send to...": the device that gets a file (or files) already in Orrby.
	 * The server copies each into the component's own storage, where it waits
	 * for the device, whether it is online or not.
	 */
	let {
		entries,
		store,
		onclosed
	}: {
		entries: { id: string; name: string }[];
		store: DevicesStore;
		/** The dialog is closed: the caller may unmount it. */
		onclosed: () => void;
	} = $props();

	const locale = getLocale();
	let open = $state(true);
	let chosen = $state('');
	let busy = $state(false);
	let error = $state<string | null>(null);

	const others = $derived(store.others);
	const target = $derived(others.find((device) => device.id === chosen) ?? null);
	const title = $derived(
		entries.length === 1
			? m.addon_devices_sendto_title({ name: entries[0].name })
			: m.addon_devices_sendto_title_many({ count: entries.length })
	);

	// Offline devices are often all "Chrome on Linux": the last time each was seen tells them apart.
	const seen = (device: Device) =>
		m.addon_devices_last_seen({
			when: formatRelativeTime(new Date(device.lastSeenAt), new Date(store.now), locale)
		});

	$effect(() => {
		if (!open) onclosed();
	});

	// The first device that is online, else the first one: Enter sends at once.
	$effect(() => {
		if (!others.some((device) => device.id === chosen)) chosen = others[0]?.id ?? '';
	});

	async function onsubmit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (!target || busy) return;
		busy = true;
		error = null;
		const { sent, refusal } = await store.sendNodes(
			target,
			entries.map((entry) => entry.id)
		);
		busy = false;
		if (sent > 0) toast.success(sentText(target));
		if (refusal === null) {
			open = false;
			return;
		}
		error =
			refusal === 'quota'
				? m.addon_devices_err_quota({ name: entries[0].name })
				: m.addon_devices_sendto_failed({ device: target.name });
		if (sent > 0) open = false;
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content onOpenAutoFocus={focusFirstControl}>
		<!-- The form stays within the window: the list scrolls, the title and the buttons do not. -->
		<form
			class="flex max-h-[calc(100dvh-4.5rem)] min-h-0 flex-col gap-4 sm:max-h-[calc(100dvh-5rem)]"
			{onsubmit}
		>
			<!-- pe-10: room for the close button, 44 px wide on a touch screen (12 px from the edge, 20 px of padding). -->
			<Dialog.Header>
				<Dialog.Title class="pe-10 break-words">{title}</Dialog.Title>
				<Dialog.Description>{m.addon_devices_sendto_description()}</Dialog.Description>
			</Dialog.Header>

			{#if !store.me}
				<p role="status" class="text-sm text-muted-foreground">
					{m.addon_devices_connecting()}
				</p>
			{:else if others.length === 0}
				<p class="rounded-lg border border-dashed p-4 text-sm text-muted-foreground">
					{m.addon_devices_none_other()}
				</p>
			{:else}
				<!-- A div, not a fieldset: a fieldset does not clip what scrolls inside it. -->
				<div
					role="radiogroup"
					aria-label={m.addon_devices_sendto_device()}
					class="-mx-1 grid min-h-0 gap-1.5 overflow-y-auto px-1 py-1"
				>
					{#each others as device (device.id)}
						<label
							class="flex cursor-pointer items-center gap-3 rounded-lg border p-3 has-checked:border-primary has-checked:bg-accent has-focus-visible:ring-[3px] has-focus-visible:ring-ring/40"
						>
							<input
								type="radio"
								name="send-to-device"
								value={device.id}
								bind:group={chosen}
								class="size-4 accent-primary"
							/>
							<span class="min-w-0 flex-1">
								<span class="block truncate font-medium">{device.name}</span>
								<span class="block text-sm text-muted-foreground">
									{device.online
										? m.addon_devices_online()
										: `${seen(device)}. ${m.addon_devices_offline_hint()}`}
								</span>
							</span>
						</label>
					{/each}
				</div>
			{/if}

			{#if error}
				<p role="alert" class="text-sm text-destructive">{error}</p>
			{/if}

			<Dialog.Footer class="shrink-0">
				<Dialog.Close type="button" class={buttonVariants({ variant: 'ghost' })}>
					{m.action_cancel()}
				</Dialog.Close>
				<Button type="submit" disabled={!target || busy}>
					{m.addon_devices_sendto_confirm()}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
