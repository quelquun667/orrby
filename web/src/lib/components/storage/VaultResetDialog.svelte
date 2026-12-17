<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import { ApiError } from '#lib/api/index.ts';
	import type { StorageBackend, User, VaultStatus } from '#lib/api/types.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { confirmMatches, resetWord, secretLabel } from '#lib/storage/vault.ts';

	/*
	 * The reset of the secrets store. It lists what will be erased and asks to
	 * type a word, because it cannot be undone. Focus enters on the word field,
	 * Tab stays inside, Escape closes, and focus goes back to the button that
	 * opened it. The page owns the call; a `vault_changed` answer (the list is
	 * out of date) keeps the dialog open on the new list.
	 */
	let {
		open = $bindable(false),
		vault,
		backend,
		users = [],
		encrypted = false,
		onreset
	}: {
		open?: boolean;
		vault: VaultStatus;
		backend: StorageBackend;
		/** The accounts, to name the two-step sign-in keys the reset erases. */
		users?: User[];
		/** 1.12.0: files are encrypted (the encryption is not off): the recovery key is required. */
		encrypted?: boolean;
		/** Resets with the fingerprint of the secrets read (and the recovery key, when files are encrypted); resolves when it is done. */
		onreset: (fingerprint: string, recoveryKey?: string) => Promise<void>;
	} = $props();

	let typed = $state('');
	let recovery = $state('');
	let busy = $state(false);
	let problem = $state<string | null>(null);
	let input = $state<HTMLInputElement | null>(null);
	let recoveryInput = $state<HTMLTextAreaElement | null>(null);
	/** The fingerprint of the secrets the person was shown: the reset only applies to those. */
	let shown = $state('');

	const locale = getLocale();
	const usernames = $derived(new Map(users.map((user) => [user.id, user.username])));
	const ready = $derived(
		confirmMatches(typed) && !busy && (!encrypted || recovery.trim() !== '')
	);

	// A fresh dialog each time it opens.
	$effect(() => {
		if (open) {
			typed = '';
			recovery = '';
			problem = null;
			busy = false;
			shown = vault.fingerprint;
		}
	});

	function focusField(event: Event) {
		event.preventDefault();
		// The first control: the recovery key comes before the word to type.
		(encrypted ? recoveryInput : input)?.focus();
	}

	async function confirm() {
		if (!ready) return;
		busy = true;
		problem = null;
		try {
			await onreset(shown, encrypted ? recovery.trim() : undefined);
			open = false;
		} catch (error) {
			if (error instanceof ApiError && error.code === 'vault_changed') {
				// The page read the vault again: show the new list and ask again.
				shown = vault.fingerprint;
				typed = '';
				problem = m.admin_vault_reset_changed();
			} else if (error instanceof ApiError && error.code === 'vault_not_locked') {
				// Someone repaired it meanwhile: nothing left to reset.
				problem = m.admin_vault_reset_not_locked();
			} else if (
				error instanceof ApiError &&
				(error.code === 'files_encrypted' || error.fields?.recoveryKey !== undefined)
			) {
				problem = m.vault_reset_recovery_wrong();
			} else if (error instanceof ApiError && error.code === 'cancelled') {
				problem = m.confirm_cancelled_note();
			} else {
				problem =
					error instanceof ApiError && error.code === 'network'
						? m.err_network()
						: m.err_generic();
			}
		} finally {
			busy = false;
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content onOpenAutoFocus={focusField}>
		<Dialog.Header>
			<Dialog.Title>{m.admin_vault_reset_title()}</Dialog.Title>
			<Dialog.Description>{m.admin_vault_reset_intro()}</Dialog.Description>
		</Dialog.Header>

		<form
			class="grid gap-4"
			novalidate
			onsubmit={(event) => {
				event.preventDefault();
				void confirm();
			}}
		>
			{#if vault.secrets.length === 0}
				<p class="text-muted-foreground">{m.admin_vault_reset_empty()}</p>
			{:else}
				<ul
					class="divide-y divide-border overflow-hidden rounded-lg border border-border-strong"
					aria-label={m.admin_vault_reset_title()}
				>
					{#each vault.secrets as secret (secret.name)}
						<li class="flex flex-wrap items-baseline justify-between gap-x-3 px-3 py-2">
							<span class="font-semibold">{secretLabel(secret.name, usernames)}</span>
							<span class="text-sm text-muted-foreground">
								{m.admin_vault_reset_saved({
									date: formatExactDate(new Date(secret.updatedAt), locale)
								})}
							</span>
						</li>
					{/each}
				</ul>
			{/if}
			{#if backend === 's3'}
				<p class="text-sm text-muted-foreground">{m.admin_vault_reset_after()}</p>
			{/if}

			{#if encrypted}
				<div class="grid gap-1.5" data-testid="vault-reset-recovery">
					<label for="vault-reset-recovery" class="font-semibold">
						{m.vault_reset_recovery_label()}
					</label>
					<textarea
						id="vault-reset-recovery"
						bind:this={recoveryInput}
						rows="3"
						bind:value={recovery}
						autocomplete="off"
						autocapitalize="characters"
						spellcheck={false}
						aria-describedby="vault-reset-recovery-hint"
						class="w-full rounded-md border border-border-strong bg-background px-3 py-2 font-mono text-sm"
					></textarea>
					<p id="vault-reset-recovery-hint" class="text-sm text-muted-foreground">
						{m.vault_reset_recovery_text()}
						{m.vault_reset_recovery_hint()}
					</p>
				</div>
			{/if}

			<Field
				id="vault-reset-word"
				label={m.admin_vault_reset_field()}
				hint={m.admin_vault_reset_hint({ word: resetWord() })}
				bind:value={typed}
				bind:ref={input}
				autocomplete="off"
				autocapitalize="characters"
				spellcheck={false}
			/>

			{#if problem}
				<p role="alert" class="flex items-start gap-1.5 text-sm text-destructive">
					<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
					<span>{problem}</span>
				</p>
			{/if}

			<Dialog.Footer>
				<Dialog.Close class={buttonVariants({ variant: 'ghost' })} disabled={busy}>
					{m.action_cancel()}
				</Dialog.Close>
				<Button type="submit" variant="destructive" disabled={!ready} loading={busy}>
					{m.admin_vault_reset_confirm()}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
