<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import { untrack } from 'svelte';
	import { api } from '#lib/api/index.ts';
	import type { FilesEncryptionCheck } from '#lib/api/types.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { downloadKeyFile, errorText, warningText } from '#lib/storage/crypt.ts';

	/*
	 * The two steps before any encryption starts (owner's decision, 2026-12-17):
	 * what the bucket keeps in the clear, then the recovery key to download,
	 * and only after the download the box that says it is stored away from
	 * this server (and, with a warning, the box that says the copies in the
	 * clear are understood). `ready` is true when everything asked is done: the
	 * button that starts the encryption (in the window of the activation, and
	 * at the end of the installation) follows it. The key itself is the
	 * server's: it goes from its answer to the downloaded file and nowhere else.
	 */
	let {
		check,
		keyId = $bindable(undefined),
		shown = false,
		ready = $bindable(false),
		accepted = $bindable(false)
	}: {
		/** What the bucket keeps, from `filesCryptCheck`; null while it is read. */
		check: FilesEncryptionCheck | null;
		/** The key made (or being made); set by the download. */
		keyId?: string;
		/** The key was downloaded before (a window closed after it): the boxes show at once. */
		shown?: boolean;
		/** Everything asked is done. */
		ready?: boolean;
		/** The copies in the clear are understood (sent as `acceptPlainCopies`). */
		accepted?: boolean;
	} = $props();

	// The first value only: a later change of `shown` does not undo a download made here.
	let downloaded = $state(untrack(() => shown));
	let stored = $state(false);
	let understood = $state(false);
	let busy = $state(false);
	let error = $state<string | null>(null);
	let name = $state<string | null>(null);

	const warnings = $derived(check?.warnings ?? []);
	const needsPlain = $derived(warnings.length > 0);

	$effect(() => {
		ready = downloaded && stored && (!needsPlain || understood);
		accepted = needsPlain && understood;
	});

	async function download() {
		busy = true;
		error = null;
		try {
			const file = await api.filesCryptKey();
			downloadKeyFile(file);
			keyId = file.keyId;
			name = file.fileName;
			downloaded = true;
		} catch (failure) {
			error = errorText(failure);
		} finally {
			busy = false;
		}
	}
</script>

<div class="flex flex-col gap-3" data-testid="crypt-key-box">
	{#if warnings.length > 0}
		<ul class="flex flex-col gap-2" data-testid="crypt-warnings">
			{#each warnings as warning (warning)}
				<li
					class="flex items-start gap-2 rounded-lg bg-warning-soft p-3 text-sm"
					data-warning={warning}
				>
					<TriangleAlertIcon
						class="mt-0.5 size-4 shrink-0 text-warning"
						aria-hidden="true"
					/>
					<span>{warningText(warning, check?.oldBucket)}</span>
				</li>
			{/each}
		</ul>
	{/if}

	{#if !downloaded}
		<p class="text-sm">{m.crypt_enable_step1()}</p>
	{/if}
	<div>
		<Button
			variant={downloaded ? 'ghost' : 'primary'}
			disabled={busy}
			onclick={download}
			data-testid="crypt-download"
		>
			{downloaded ? m.crypt_recovery_again() : m.crypt_recovery_download()}
		</Button>
	</div>
	{#if name}
		<p class="text-sm text-muted-foreground" role="status" data-testid="crypt-downloaded">
			{m.crypt_key_downloaded({ name })}
		</p>
	{/if}
	{#if error}
		<p role="alert" class="flex items-start gap-1.5 text-sm text-destructive">
			<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
			<span>{error}</span>
		</p>
	{/if}

	{#if downloaded}
		<div class="flex flex-col gap-2 text-sm">
			<label class="flex items-start gap-2 font-medium">
				<input
					type="checkbox"
					class="mt-0.5 size-4 accent-primary"
					bind:checked={stored}
					data-testid="crypt-stored"
				/>
				<span>{m.crypt_recovery_stored()}</span>
			</label>
			{#if needsPlain}
				<label class="flex items-start gap-2 font-medium">
					<input
						type="checkbox"
						class="mt-0.5 size-4 accent-primary"
						bind:checked={understood}
						data-testid="crypt-accept-plain"
					/>
					<span>{m.crypt_accept_plain()}</span>
				</label>
			{/if}
		</div>
	{/if}
</div>
