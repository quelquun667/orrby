<script lang="ts">
	import KeyRoundIcon from '@lucide/svelte/icons/key-round';
	import { page } from '$app/state';
	import { api, ApiError } from '#lib/api/index.ts';
	import type { AccountSso } from '#lib/api/types.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { ssoBackMessage, ssoErrorMessage } from '#lib/account/sso.ts';
	import { formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Account, single sign-on (v0.7, plan §1.7.5): the person links their
	 * account to the provider, after giving their password again (and their
	 * code when two-step sign-in is on), or unlinks it with the password.
	 * POST /account/sso/link answers the provider's address; the provider
	 * brings the browser back here with `?sso=<code>`. Shown only when single
	 * sign-on is on.
	 */

	let status = $state<AccountSso | null>(null);
	let open = $state(false);
	let mode = $state<'link' | 'unlink'>('link');
	let password = $state('');
	let code = $state('');
	let error = $state('');
	let busy = $state(false);
	let done = $state('');
	const locale = getLocale();
	const back = page.url.searchParams.get('sso');

	async function load() {
		try {
			status = await api.directory.accountSso();
		} catch {
			status = null;
		}
	}
	void load();

	function ask(next: 'link' | 'unlink') {
		mode = next;
		password = code = error = '';
		done = '';
		open = true;
	}

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		if (password === '') {
			error = m.account_sso_err_password();
			return;
		}
		busy = true;
		error = '';
		try {
			if (mode === 'link') {
				const { url } = await api.directory.linkSso(
					password,
					status?.needsCode ? code : undefined
				);
				window.location.assign(url);
				return;
			}
			if (status?.needsCode) await api.directory.unlinkSso(password, code);
			else await api.directory.unlinkSso(password);
			open = false;
			done = m.account_sso_back_unlinked();
			await load();
		} catch (failure) {
			error = ssoErrorMessage(failure instanceof ApiError ? failure.code : '');
		} finally {
			busy = false;
		}
	}
</script>

{#if status?.enabled}
	<section
		id="sso"
		aria-labelledby="account-sso-title"
		class="mt-6 rounded-xl border border-border-strong bg-card p-4 md:p-5"
		data-account-sso
	>
		<div class="flex flex-wrap items-start justify-between gap-3">
			<div class="flex items-start gap-3">
				<KeyRoundIcon
					class={[
						'mt-0.5 size-5 shrink-0',
						status.linked ? 'text-primary' : 'text-muted-foreground'
					]}
					aria-hidden="true"
				/>
				<div>
					<h2 id="account-sso-title" class="font-semibold">{m.account_sso_title()}</h2>
					<p
						class={status.linked
							? 'font-semibold text-primary'
							: 'text-muted-foreground'}
						data-sso-state
					>
						{#if status.linked && status.linkedAt}
							{m.account_sso_linked({
								name: status.label,
								date: formatExactDate(new Date(status.linkedAt), locale)
							})}
						{:else if status.linked}
							{m.account_sso_linked_now({ name: status.label })}
						{:else}
							{m.account_sso_not_linked()}
						{/if}
					</p>
				</div>
			</div>
			{#if status.canLink}
				<Button onclick={() => ask('link')} data-sso-link>{m.account_sso_link()}</Button>
			{/if}
		</div>
		{#if status.linked && status.identity}
			<p class="mt-3 text-sm" data-sso-identity>
				{m.account_sso_identity({ identity: status.identity })}
			</p>
		{/if}
		<p class="mt-3 text-sm text-muted-foreground" data-sso-intro>
			{#if session.user?.directoryKind === 'entra'}
				<!-- 1.11.0: the sync made this account and links it itself: nothing to do here. -->
				{m.account_sso_entra_linked({ name: status.label })}
			{:else if status.linked && status.passwordOff}
				<!-- #325: the administrator's option; the reason "Unlink" is not offered. -->
				{m.account_sso_password_off({ name: status.label })}
			{:else if status.canLink && status.passwordOff}
				{m.account_sso_intro_password_off({ name: status.label })}
			{:else if status.canLink || status.canUnlink}
				{m.account_sso_intro({ name: status.label })}
			{:else}
				{m.account_sso_sso_only({ name: status.label })}
			{/if}
		</p>
		{#if back && !done}
			<p
				role={back === 'linked' ? 'status' : 'alert'}
				class={['mt-3 text-sm', back === 'linked' ? '' : 'text-destructive']}
				data-sso-back
			>
				{ssoBackMessage(back)}
			</p>
		{/if}
		{#if done}
			<p role="status" class="mt-3 text-sm" data-sso-back>{done}</p>
		{/if}
		{#if status.canUnlink}
			<div class="mt-3">
				<Button
					variant="ghost"
					class="text-destructive"
					onclick={() => ask('unlink')}
					data-sso-unlink
				>
					{m.account_sso_unlink()}
				</Button>
			</div>
		{/if}
	</section>

	<Dialog.Root bind:open>
		<Dialog.Content onOpenAutoFocus={focusFirstControl}>
			<form class="flex flex-col gap-4" onsubmit={submit} novalidate>
				<Dialog.Header>
					<Dialog.Title>
						{mode === 'link'
							? m.account_sso_link_title({ name: status.label })
							: m.account_sso_unlink_title({ name: status.label })}
					</Dialog.Title>
					<Dialog.Description>
						{mode === 'link'
							? m.account_sso_link_text({ name: status.label })
							: m.account_sso_unlink_text({ name: status.label })}
					</Dialog.Description>
				</Dialog.Header>
				<Field
					id="sso-password"
					label={m.account_sso_password()}
					bind:value={password}
					password
					autocomplete="current-password"
				/>
				{#if status.needsCode}
					<Field
						id="sso-code"
						label={m.account_sso_code()}
						bind:value={code}
						autocomplete="one-time-code"
					/>
				{/if}
				{#if error}
					<p role="alert" class="text-sm text-destructive" data-sso-error>{error}</p>
				{/if}
				<Dialog.Footer>
					<Dialog.Close type="button" class={buttonVariants({ variant: 'secondary' })}>
						{m.account_sso_cancel()}
					</Dialog.Close>
					<Button
						type="submit"
						disabled={busy}
						variant={mode === 'unlink' ? 'destructive' : 'primary'}
					>
						{mode === 'link'
							? m.account_sso_link_go({ name: status.label })
							: m.account_sso_unlink_go()}
					</Button>
				</Dialog.Footer>
			</form>
		</Dialog.Content>
	</Dialog.Root>
{/if}
