<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import { api } from '#lib/api/index.ts';
	import type { FilesEncryptionCheck } from '#lib/api/types.ts';
	import ReauthDialog from '#lib/components/app/ReauthDialog.svelte';
	import CryptKeyBox from '#lib/components/storage/crypt/CryptKeyBox.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { errorText, refusalText } from '#lib/storage/crypt.ts';

	/*
	 * The end of an installation that chose to encrypt the files (A-M3): the
	 * key was made with the account and nothing is encrypted yet. The person
	 * downloads the recovery key, ticks that it is stored away from this
	 * server, and only then "Encrypt and go to Orrby" starts the encryption
	 * (no file yet: the state goes to "on" at once). "Encrypt later" opens
	 * Orrby without starting anything: the server stays in the clear, and the
	 * Storage page offers to finish. Loaded only when the encryption was chosen.
	 *
	 * The key and the start are sensitive actions: when the last confirmation is
	 * older than the window (the person went to store the key away), the server
	 * asks again, and only the app shell mounts the confirmation window, which
	 * this page is not part of. So it is mounted here (1.12.0, review M3).
	 */
	let { onopen }: { onopen: () => void } = $props();

	let check = $state<FilesEncryptionCheck | null>(null);
	let keyId = $state<string | undefined>(undefined);
	let ready = $state(false);
	let accepted = $state(false);
	let busy = $state(false);
	let error = $state<string | null>(null);

	$effect(() => {
		void api
			.filesCryptCheck()
			.then((answer) => (check = answer))
			// A bucket that does not answer must not hide the key, and its guards count as
			// unknown, as for the server (which reads them again at the start): the second
			// box shows, or "Encrypt" would be refused for the plain copies nobody accepted.
			.catch(
				() =>
					(check = {
						versioning: 'unknown',
						objectLock: 'unknown',
						replication: 'unknown',
						warnings: ['versions_unknown', 'object_lock', 'replication'],
						objects: 0,
						bytes: 0
					})
			);
	});

	async function encrypt() {
		if (!ready || !keyId || busy || check?.refusal) return;
		busy = true;
		error = null;
		try {
			await api.filesCryptStart({ keyId, keyStored: true, acceptPlainCopies: accepted });
			onopen();
		} catch (failure) {
			error = errorText(failure);
			busy = false;
		}
	}
</script>

<section
	class="mt-2 flex w-full max-w-md flex-col gap-3 text-left"
	aria-labelledby="setup-recovery-title"
	data-testid="setup-recovery"
>
	<h2 id="setup-recovery-title" class="text-lg font-semibold">
		{m.setup_summary_recovery_title()}
	</h2>
	<p class="text-sm">{m.crypt_loss()}</p>
	{#if check?.refusal}
		<!-- The server will not encrypt now (a move or a restore is running...): say why, and leave "Encrypt later". -->
		<p
			role="alert"
			class="flex items-start gap-1.5 text-sm"
			data-testid="setup-encrypt-refusal"
		>
			<CircleAlertIcon class="mt-0.5 size-4 shrink-0 text-destructive" aria-hidden="true" />
			<span>{refusalText(check.refusal)} {m.setup_encrypt_refused_later()}</span>
		</p>
	{:else if check}
		<CryptKeyBox {check} bind:keyId bind:ready bind:accepted />
	{/if}
	{#if error}
		<p role="alert" class="flex items-start gap-1.5 text-sm text-destructive">
			<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
			<span>{error}</span>
		</p>
	{/if}
	<div class="flex flex-wrap items-center gap-3">
		<Button
			disabled={!ready || busy || !!check?.refusal}
			loading={busy}
			onclick={encrypt}
			data-testid="setup-encrypt-go"
		>
			{m.setup_summary_encrypt_go()}
		</Button>
		<Button variant="ghost" disabled={busy} onclick={onopen} data-testid="setup-encrypt-later">
			{m.setup_summary_encrypt_later()}
		</Button>
	</div>
</section>
<ReauthDialog />
