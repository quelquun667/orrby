<script lang="ts">
	import MonitorSmartphoneIcon from '@lucide/svelte/icons/monitor-smartphone';
	import PencilIcon from '@lucide/svelte/icons/pencil';
	import SmartphoneIcon from '@lucide/svelte/icons/smartphone';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import UploadIcon from '@lucide/svelte/icons/upload';
	import XIcon from '@lucide/svelte/icons/x';
	import { tick } from 'svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import { Progress } from '#lib/components/ui/progress/index.ts';
	import { formatBytes, formatRelativeTime } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import IncomingCard from './IncomingCard.svelte';
	import { percent } from './rules.ts';
	import type { DevicesStore } from './store.svelte.ts';
	import { fateText, refusalText } from './texts.ts';
	import type { Device } from './types';

	/*
	 * The Devices dialog: this device (renamed here), the others (drop a file
	 * on one, or choose it), the files going up with their progress, and the
	 * files waiting for this device.
	 */
	let { store }: { store: DevicesStore } = $props();

	const locale = getLocale();

	let renaming = $state(false);
	let draft = $state('');
	let renameFailed = $state(false);
	let renameInput = $state<HTMLInputElement | null>(null);
	/** The device a file is being dragged over. */
	let over = $state<string | null>(null);
	let picker = $state<HTMLInputElement | null>(null);
	let pickFor = $state<Device | null>(null);
	/** The offline device whose "Forget" is being confirmed. */
	let forgetting = $state.raw<Device | null>(null);
	let forgetFailed = $state(false);
	let busy = $state(false);

	/** The confirmation opens over the Devices dialog: its focus goes to the innermost box, on Cancel. */
	function focusCancel(event: Event): void {
		event.preventDefault();
		const boxes = document.querySelectorAll<HTMLElement>(
			'[data-slot="dialog-content"][data-state="open"]'
		);
		boxes[boxes.length - 1]?.querySelector<HTMLElement>('button')?.focus();
	}

	async function forget(): Promise<void> {
		const device = forgetting;
		if (!device || busy) return;
		busy = true;
		forgetFailed = false;
		try {
			await store.forget(device);
			forgetting = null;
		} catch {
			forgetFailed = true;
		} finally {
			busy = false;
		}
	}

	async function startRename(): Promise<void> {
		draft = store.me?.name ?? '';
		renameFailed = false;
		renaming = true;
		await tick();
		renameInput?.focus();
		renameInput?.select();
	}

	async function rename(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		try {
			if (await store.rename(draft)) renaming = false;
			else renameFailed = true;
		} catch {
			renameFailed = true;
		}
	}

	function cancelRename(event: KeyboardEvent): void {
		if (event.key !== 'Escape') return;
		// The rename is put off, not the dialog.
		event.stopPropagation();
		renaming = false;
	}

	function dragsFiles(event: DragEvent): boolean {
		return event.dataTransfer?.types.includes('Files') ?? false;
	}

	function drop(device: Device, event: DragEvent): void {
		event.preventDefault();
		over = null;
		const files = [...(event.dataTransfer?.files ?? [])];
		if (files.length > 0) void store.sendFiles(device, files);
	}

	function choose(device: Device): void {
		pickFor = device;
		picker?.click();
	}

	function chosen(): void {
		const files = [...(picker?.files ?? [])];
		if (pickFor && files.length > 0) void store.sendFiles(pickFor, files);
		if (picker) picker.value = '';
	}

	const seen = (device: Device) =>
		m.addon_devices_last_seen({
			when: formatRelativeTime(new Date(device.lastSeenAt), new Date(store.now), locale)
		});
</script>

<Dialog.Root bind:open={store.dialogOpen}>
	<Dialog.Content onOpenAutoFocus={focusFirstControl} class="sm:max-w-xl">
		<div class="grid gap-4">
			<Dialog.Header>
				<Dialog.Title>{m.addon_devices_title()}</Dialog.Title>
				<Dialog.Description>{m.addon_devices_intro()}</Dialog.Description>
			</Dialog.Header>

			{#if store.link === 'replaced'}
				<div class="grid gap-2 rounded-lg border bg-muted/50 p-3 text-sm" role="status">
					<p>{m.addon_devices_replaced()}</p>
					<div>
						<Button type="button" size="sm" onclick={() => store.resume()}>
							{m.addon_devices_use_here()}
						</Button>
					</div>
				</div>
			{:else if store.failure === 'too_many'}
				<p role="alert" class="text-sm text-destructive">{m.addon_devices_too_many()}</p>
			{:else if store.link === 'connecting'}
				<p role="status" class="text-sm text-muted-foreground">
					{m.addon_devices_connecting()}
				</p>
			{:else if store.link === 'reconnecting'}
				<p role="status" class="text-sm text-muted-foreground">
					{m.addon_devices_reconnecting()}
				</p>
			{/if}

			<div class="grid max-h-[62dvh] grid-cols-[minmax(0,1fr)] gap-5 overflow-y-auto pe-1">
				{#if store.me}
					<section class="grid gap-2">
						<div class="flex items-center gap-3 rounded-lg border p-3">
							<MonitorSmartphoneIcon
								class="size-5 shrink-0 text-primary-ink"
								aria-hidden="true"
							/>
							{#if renaming}
								<form
									class="flex min-w-0 flex-1 items-center gap-2"
									onsubmit={rename}
								>
									<Input
										bind:ref={renameInput}
										bind:value={draft}
										aria-label={m.addon_devices_rename_label()}
										aria-invalid={renameFailed || undefined}
										maxlength={60}
										autocomplete="off"
										class="h-9 min-w-0 flex-1"
										onkeydown={cancelRename}
									/>
									<Button type="submit" size="sm">{m.action_save()}</Button>
									<Button
										type="button"
										size="sm"
										variant="ghost"
										onclick={() => (renaming = false)}
									>
										{m.action_cancel()}
									</Button>
								</form>
							{:else}
								<div class="min-w-0 flex-1">
									<p class="truncate font-semibold">{store.me.name}</p>
									<p class="text-sm text-muted-foreground">
										{m.addon_devices_this()}
									</p>
								</div>
								<Button
									type="button"
									variant="ghost"
									size="icon"
									aria-label={m.addon_devices_rename()}
									onclick={startRename}
								>
									<PencilIcon class="size-4" aria-hidden="true" />
								</Button>
							{/if}
						</div>
						{#if renameFailed}
							<p role="alert" class="text-sm text-destructive">
								{m.addon_devices_rename_failed()}
							</p>
						{/if}
					</section>
				{/if}

				<section class="grid gap-2" aria-label={m.addon_devices_others_label()}>
					{#if store.others.length === 0}
						<p
							class="rounded-lg border border-dashed p-4 text-sm text-muted-foreground"
						>
							{m.addon_devices_none_other()}
						</p>
					{:else}
						<ul class="grid grid-cols-[minmax(0,1fr)] gap-2">
							{#each store.others as device (device.id)}
								<li
									class="grid gap-2 rounded-lg border p-3 transition-colors data-[over=true]:border-primary data-[over=true]:bg-accent"
									data-over={over === device.id}
									data-device={device.id}
									ondragenter={(event) => {
										if (dragsFiles(event)) over = device.id;
									}}
									ondragover={(event) => {
										if (!dragsFiles(event)) return;
										event.preventDefault();
										over = device.id;
									}}
									ondragleave={(event) => {
										if (
											!event.currentTarget.contains(
												event.relatedTarget as Node | null
											)
										)
											over = null;
									}}
									ondrop={(event) => drop(device, event)}
								>
									<div class="flex flex-wrap items-center gap-x-3 gap-y-2">
										<div
											class="flex min-w-0 flex-1 basis-44 items-center gap-3"
										>
											<SmartphoneIcon
												class="size-5 shrink-0 text-muted-foreground"
												aria-hidden="true"
											/>
											<div class="min-w-0 flex-1">
												<p class="truncate font-semibold">{device.name}</p>
												<p
													class="flex items-center gap-1.5 text-sm text-muted-foreground"
												>
													<span
														class="size-2 shrink-0 rounded-full {device.online
															? 'bg-primary'
															: 'bg-muted-foreground/50'}"
														aria-hidden="true"
													></span>
													<span class="min-w-0">
														{device.online
															? m.addon_devices_online()
															: seen(device)}
													</span>
												</p>
											</div>
										</div>
										<div class="flex shrink-0 flex-wrap items-center gap-2">
											<Button
												type="button"
												size="sm"
												variant="secondary"
												aria-label={m.addon_devices_send_file_to({
													name: device.name
												})}
												onclick={() => choose(device)}
											>
												<UploadIcon class="size-4" aria-hidden="true" />
												{m.addon_devices_send_file()}
											</Button>
											{#if !device.online}
												<Button
													type="button"
													size="sm"
													variant="ghost"
													aria-label={m.addon_devices_forget_label({
														name: device.name
													})}
													onclick={() => {
														forgetFailed = false;
														forgetting = device;
													}}
												>
													<Trash2Icon class="size-4" aria-hidden="true" />
													{m.addon_devices_forget()}
												</Button>
											{/if}
										</div>
									</div>
									{#if over === device.id}
										<p class="text-sm font-medium text-primary-ink">
											{m.addon_devices_drop_here({ name: device.name })}
										</p>
									{:else if !device.online}
										<p class="text-xs text-muted-foreground">
											{m.addon_devices_offline_hint()}
										</p>
									{/if}
								</li>
							{/each}
						</ul>
					{/if}
				</section>

				{#if store.outgoing.length > 0}
					<section class="grid gap-2" aria-label={m.addon_devices_sending_label()}>
						<h3 class="text-sm font-semibold">{m.addon_devices_sending_label()}</h3>
						<ul class="grid gap-2">
							{#each store.outgoing as row (row.key)}
								<li class="grid gap-1.5 rounded-lg border p-3">
									<div class="flex items-center gap-2">
										<p
											class="min-w-0 flex-1 truncate font-medium"
											title={row.name}
										>
											{row.name}
										</p>
										<Button
											type="button"
											variant="ghost"
											size="icon"
											class="size-8"
											aria-label={row.phase === 'sending' ||
											row.phase === 'waiting'
												? m.addon_devices_cancel_send({ name: row.name })
												: m.addon_devices_clear_row({ name: row.name })}
											onclick={() =>
												row.phase === 'sending' || row.phase === 'waiting'
													? void store.cancel(row)
													: store.hide(row)}
										>
											<XIcon class="size-4" aria-hidden="true" />
										</Button>
									</div>
									{#if row.phase === 'sending'}
										<Progress
											value={percent(row.sent, row.size)}
											aria-label={m.addon_devices_progress_label({
												name: row.name
											})}
										/>
										<p class="text-xs text-muted-foreground">
											{m.addon_devices_sending_to({ device: row.toName })} · {m.addon_devices_progress(
												{
													sent: formatBytes(row.sent, locale),
													size: formatBytes(row.size, locale)
												}
											)}
										</p>
									{:else if row.phase === 'failed'}
										<p role="alert" class="text-sm text-destructive">
											{refusalText(row.name, row.refusal)}
										</p>
									{:else}
										<p class="text-sm text-muted-foreground">
											{fateText(row.phase, row.toName)}
										</p>
									{/if}
								</li>
							{/each}
						</ul>
					</section>
				{/if}

				{#if store.incoming.length > 0}
					<section class="grid gap-2" aria-label={m.addon_devices_incoming_title()}>
						<h3 class="text-sm font-semibold">{m.addon_devices_incoming_title()}</h3>
						<ul class="grid gap-2">
							{#each store.incoming as send (send.id)}
								<li class="rounded-lg border p-3">
									<IncomingCard {send} {store} />
								</li>
							{/each}
						</ul>
					</section>
				{/if}
			</div>
		</div>
		<input
			bind:this={picker}
			type="file"
			multiple
			class="hidden"
			tabindex="-1"
			aria-hidden="true"
			onchange={chosen}
		/>
	</Dialog.Content>
</Dialog.Root>

<Dialog.Root bind:open={() => forgetting !== null, (open) => !open && (forgetting = null)}>
	<Dialog.Content onOpenAutoFocus={focusCancel}>
		<form
			class="grid gap-4"
			onsubmit={(event) => {
				event.preventDefault();
				void forget();
			}}
		>
			<Dialog.Header>
				<Dialog.Title class="break-words">
					{m.addon_devices_forget_title({ name: forgetting?.name ?? '' })}
				</Dialog.Title>
				<Dialog.Description>{m.addon_devices_forget_description()}</Dialog.Description>
			</Dialog.Header>
			{#if forgetFailed}
				<p role="alert" class="text-sm text-destructive">
					{m.addon_devices_forget_failed({ name: forgetting?.name ?? '' })}
				</p>
			{/if}
			<Dialog.Footer>
				<Dialog.Close type="button" class={buttonVariants({ variant: 'ghost' })}>
					{m.action_cancel()}
				</Dialog.Close>
				<Button type="submit" variant="destructive" disabled={busy}>
					{m.addon_devices_forget_confirm()}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
