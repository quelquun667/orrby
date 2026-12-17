<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import { tick, type Component } from 'svelte';
	import { api, ApiError } from '#lib/api/index.ts';
	import type { AdminStorage, FilesEncryption } from '#lib/api/types.ts';
	import CryptProgress from '#lib/components/storage/crypt/CryptProgress.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		downloadKeyFile,
		errorText,
		isPass,
		isPrepared,
		oldS3Kept
	} from '#lib/storage/crypt.ts';

	/*
	 * Administration > Storage, under the S3 section: the encryption of the
	 * files in the bucket. Off, it says what it protects and what it does not,
	 * and offers "Turn on" (a window in two steps, loaded when it is first
	 * asked for). On, it gives the key, the date of the last download of the
	 * recovery key and the way to turn it off. In between, the pass: its
	 * progress, its pauses and its problems. The page gives the storage it read
	 * and is told when a pass ended, so it reads the storage again.
	 */
	let {
		storage,
		onchanged
	}: {
		storage: AdminStorage;
		/** A pass ended: read the storage again (the files changed). */
		onchanged: () => void;
	} = $props();

	const locale = getLocale();
	let encryption = $derived<FilesEncryption | null>(storage.encryption ?? null);

	let busy = $state(false);
	let error = $state<string | null>(null);

	// The windows are loaded when first asked for (not part of the page's own code).
	// eslint-disable-next-line @typescript-eslint/no-explicit-any
	let EnableDialog = $state<Component<any> | null>(null);
	// eslint-disable-next-line @typescript-eslint/no-explicit-any
	let DisableDialog = $state<Component<any> | null>(null);
	let enableOpen = $state(false);
	let disableOpen = $state(false);

	function apply(next: FilesEncryption | null) {
		const was = isPass(encryption);
		encryption = next;
		if (was && !isPass(next)) onchanged();
	}

	async function read() {
		try {
			apply((await api.adminStorage()).encryption ?? null);
		} catch {
			// The page already says when the server is out of reach.
		}
	}

	/** One action: what it answers replaces the state; a refusal is said and the state read again. */
	async function act(call: () => Promise<{ encryption: FilesEncryption }>) {
		busy = true;
		error = null;
		try {
			apply((await call()).encryption);
		} catch (failure) {
			error = errorText(failure);
			if (failure instanceof ApiError && failure.code !== 'cancelled') await read();
		} finally {
			busy = false;
		}
	}

	async function openEnable() {
		EnableDialog ??= (await import('#lib/components/storage/crypt/CryptEnableDialog.svelte'))
			.default;
		// Mounted closed first, so the opener is recorded and gets the focus back.
		await tick();
		enableOpen = true;
	}

	async function openDisable() {
		DisableDialog ??= (await import('#lib/components/storage/crypt/CryptDisableDialog.svelte'))
			.default;
		await tick();
		disableOpen = true;
	}

	async function downloadAgain() {
		busy = true;
		error = null;
		try {
			downloadKeyFile(await api.filesCryptKey());
			await read();
		} catch (failure) {
			error = errorText(failure);
		} finally {
			busy = false;
		}
	}

	const shownAt = $derived(
		encryption?.recoveryShownAt
			? formatExactDate(new Date(encryption.recoveryShownAt * 1000), locale)
			: null
	);
</script>

{#if encryption}
	<section aria-labelledby="crypt-title" class="flex flex-col gap-3" data-testid="crypt-section">
		<h3 id="crypt-title" class="text-lg font-semibold">{m.crypt_title()}</h3>
		{#if error}
			<p role="alert" class="flex items-start gap-1.5 text-sm text-destructive">
				<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
				<span>{error}</span>
			</p>
		{/if}
		{#if isPass(encryption)}
			<CryptProgress
				{encryption}
				{busy}
				onupdate={(next) => next && apply(next)}
				onpause={() => act(() => api.filesCryptPause())}
				onresume={() => act(() => api.filesCryptResume())}
				onretry={() => act(() => api.filesCryptRetry())}
				ondisable={openDisable}
				onapprove={(seen) => act(() => api.filesCryptApprove(seen))}
				onagain={openEnable}
			/>
		{:else if encryption.state === 'on'}
			<div class="flex flex-col gap-3 rounded-lg border border-border p-4">
				<p class="font-semibold" data-testid="crypt-on">{m.crypt_on()}</p>
				{#if encryption.keyId}
					<p class="font-mono text-sm" data-testid="crypt-key-id">
						{m.crypt_key_id({ id: encryption.keyId })}
					</p>
				{/if}
				<p class="text-sm text-muted-foreground" data-testid="crypt-recovery-date">
					{shownAt ? m.crypt_recovery_shown({ date: shownAt }) : m.crypt_recovery_never()}
				</p>
				{#if encryption.versionsRemoved > 0}
					<p class="text-sm text-muted-foreground">
						{m.crypt_versions_removed({ count: encryption.versionsRemoved })}
					</p>
				{/if}
				{#if encryption.versionsKept > 0}
					<p class="text-sm text-muted-foreground" data-testid="crypt-versions-kept">
						{m.crypt_versions_kept({ count: encryption.versionsKept })}
					</p>
				{/if}
				<div class="flex flex-wrap gap-2">
					<Button
						variant="secondary"
						disabled={busy}
						onclick={downloadAgain}
						data-testid="crypt-download-again"
					>
						{m.crypt_recovery_again()}
					</Button>
					<Button
						variant="ghost"
						disabled={busy}
						onclick={openDisable}
						data-testid="crypt-disable"
					>
						{m.crypt_disable()}
					</Button>
				</div>
			</div>
		{:else}
			<div class="flex flex-col gap-3 rounded-lg border border-border p-4">
				<p class="text-sm">{m.crypt_text()}</p>
				<p class="text-sm font-semibold">{m.crypt_loss()}</p>
				{#if isPrepared(encryption)}
					<p class="text-sm" role="status" data-testid="crypt-pending">
						{m.crypt_pending()}
					</p>
				{/if}
				<div>
					<Button disabled={busy} onclick={openEnable} data-testid="crypt-enable-open">
						{isPrepared(encryption) ? m.crypt_finish_enable() : m.crypt_enable()}
					</Button>
				</div>
			</div>
		{/if}
	</section>

	{#if EnableDialog}
		<EnableDialog bind:open={enableOpen} {encryption} onstarted={apply} />
	{/if}
	{#if DisableDialog}
		<DisableDialog
			bind:open={disableOpen}
			oldKept={oldS3Kept(storage)}
			onconfirm={() => act(() => api.filesCryptDisable())}
		/>
	{/if}
{/if}
