<!-- Account, the person's API tokens (#276): create one (its secret shown once, to copy), see them, revoke one. This file belongs to #276 alone. -->
<script lang="ts">
	import KeyRoundIcon from '@lucide/svelte/icons/key-round';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import { toast } from 'svelte-sonner';
	import { copyText } from '#lib/clipboard.ts';
	import { api } from '#lib/api/index.ts';
	import type { ApiToken, ApiTokenScope, CreateApiTokenResponse } from '#lib/api/types.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Input } from '#lib/components/ui/input/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { formatRelativeTime } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		TOKEN_DEFAULT_EXPIRY,
		TOKEN_EXPIRIES,
		createErrorMessages,
		expiryLabel,
		scopeLabel,
		sortTokens,
		stateLabel,
		tokenDates
	} from './token-view.ts';

	const locale = getLocale();
	const field =
		'h-10 w-full rounded-md border border-input bg-secondary px-2 text-base outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 pointer-coarse:h-11';

	let tokens = $state<ApiToken[] | null>(null);
	let failed = $state(false);
	let name = $state('');
	let scope = $state<ApiTokenScope>('read');
	let days = $state<number>(TOKEN_DEFAULT_EXPIRY);
	let busy = $state(false);
	let nameError = $state('');
	let formError = $state('');
	let created = $state<CreateApiTokenResponse | null>(null);
	let confirming = $state<number | null>(null);
	let secretBox = $state<HTMLInputElement | null>(null);
	let createButton = $state<HTMLButtonElement | null>(null);

	async function load() {
		failed = false;
		try {
			tokens = (await api.teams.tokens.list()).tokens;
		} catch {
			failed = true;
		}
	}
	void load();

	async function create(event: SubmitEvent) {
		event.preventDefault();
		if (busy) return;
		busy = true;
		nameError = '';
		formError = '';
		try {
			created = await api.teams.tokens.create({ name, scope, expiresInDays: days });
			name = '';
			await load();
			queueMicrotask(() => secretBox?.select());
		} catch (err) {
			const msg = createErrorMessages(err);
			nameError = msg.name ?? '';
			formError = msg.form ?? '';
		} finally {
			busy = false;
		}
	}

	async function copy() {
		if (!created) return;
		if (await copyText(created.secret)) {
			toast.success(m.tokens_copied());
		} else {
			secretBox?.select();
			toast.error(m.tokens_copy_failed());
		}
	}

	function done() {
		created = null;
		createButton?.focus();
	}

	async function revoke(token: ApiToken) {
		try {
			await api.teams.tokens.revoke(token.id);
			confirming = null;
			toast.success(m.tokens_revoked_toast());
			await load();
		} catch {
			toast.error(m.tokens_revoke_failed());
		}
	}

	const sorted = $derived(tokens ? sortTokens(tokens) : []);
</script>

<section
	aria-labelledby="tokens-title"
	class="mt-6 rounded-xl border border-border-strong bg-card p-4 md:p-5"
>
	<div class="flex items-start gap-3">
		<KeyRoundIcon class="mt-0.5 size-5 shrink-0 text-muted-foreground" aria-hidden="true" />
		<div class="min-w-0">
			<h2 id="tokens-title" class="font-semibold">{m.tokens_title()}</h2>
			<p class="text-muted-foreground">{m.tokens_intro()}</p>
		</div>
	</div>

	{#if created}
		<div
			class="mt-4 rounded-lg border border-primary/40 bg-primary/5 p-3"
			role="status"
			aria-live="polite"
		>
			<p class="font-semibold">{m.tokens_secret_title()}</p>
			<p class="text-muted-foreground">{m.tokens_secret_hint()}</p>
			<div class="mt-2 flex flex-col gap-2 sm:flex-row">
				<Input
					bind:ref={secretBox}
					readonly
					value={created.secret}
					aria-label={m.tokens_secret_label({ name: created.token.name })}
					class="font-mono text-sm"
					onfocus={(e: FocusEvent) => (e.currentTarget as HTMLInputElement).select()}
				/>
				<Button type="button" variant="secondary" onclick={copy}>
					<CopyIcon class="size-4" aria-hidden="true" />
					{m.tokens_copy()}
				</Button>
			</div>
			<Button type="button" class="mt-2" onclick={done}>{m.tokens_done()}</Button>
		</div>
	{/if}

	<form class="mt-4 grid gap-3 md:grid-cols-[1fr_auto_auto]" onsubmit={create} novalidate>
		<h3 class="sr-only">{m.tokens_new_title()}</h3>
		<div class="flex flex-col gap-1">
			<label for="token-name" class="font-medium">{m.tokens_name_label()}</label>
			<Input
				id="token-name"
				bind:value={name}
				maxlength={80}
				autocomplete="off"
				placeholder={m.tokens_name_placeholder()}
				aria-invalid={nameError ? 'true' : undefined}
				aria-describedby={nameError ? 'token-name-error' : undefined}
			/>
			{#if nameError}
				<p id="token-name-error" class="text-destructive">{nameError}</p>
			{/if}
		</div>
		<div class="flex flex-col gap-1">
			<label for="token-scope" class="font-medium">{m.tokens_scope_label()}</label>
			<select id="token-scope" class={field} bind:value={scope}>
				<option value="read">{m.tokens_scope_read()}</option>
				<option value="read_write">{m.tokens_scope_read_write()}</option>
			</select>
		</div>
		<div class="flex flex-col gap-1">
			<label for="token-expiry" class="font-medium">{m.tokens_expiry_label()}</label>
			<select id="token-expiry" class={field} bind:value={days}>
				{#each TOKEN_EXPIRIES as choice (choice)}
					<option value={choice}>{expiryLabel(choice)}</option>
				{/each}
			</select>
		</div>
		<div class="md:col-span-3">
			<Button type="submit" bind:ref={createButton} disabled={busy}>
				{m.tokens_create()}
			</Button>
			{#if formError}
				<p class="mt-2 text-destructive" role="alert">{formError}</p>
			{/if}
		</div>
	</form>

	<h3 class="mt-6 font-semibold">{m.tokens_list_title()}</h3>
	{#if failed}
		<p class="mt-2 text-destructive">{m.tokens_load_failed()}</p>
		<Button type="button" variant="secondary" class="mt-2" onclick={load}>
			{m.tokens_retry()}
		</Button>
	{:else if tokens === null}
		<Skeleton class="mt-2 h-16 w-full" />
	{:else if sorted.length === 0}
		<p class="mt-2 text-muted-foreground">{m.tokens_empty()}</p>
	{:else}
		<ul class="mt-2 flex flex-col divide-y divide-border">
			{#each sorted as token (token.id)}
				<li class="flex flex-col gap-2 py-3 sm:flex-row sm:items-start sm:justify-between">
					<div class="min-w-0">
						<p class="flex flex-wrap items-center gap-2">
							<span class="font-semibold break-words">{token.name}</span>
							<span class="rounded-full bg-secondary px-2 text-sm">
								{scopeLabel(token.scope)}
							</span>
							<span
								class={token.state === 'active'
									? 'text-sm font-semibold text-primary'
									: 'text-sm text-muted-foreground'}
							>
								{stateLabel(token.state)}
							</span>
						</p>
						<p class="text-muted-foreground">{tokenDates(token, locale)}</p>
						<p class="text-muted-foreground">
							{token.lastUsedAt
								? m.tokens_last_used({
										when: formatRelativeTime(
											new Date(token.lastUsedAt),
											new Date(),
											locale
										)
									})
								: m.tokens_never_used()}
						</p>
						{#if confirming === token.id}
							<p class="mt-2" role="alert">
								{m.tokens_revoke_confirm({ name: token.name })}
							</p>
							<div class="mt-2 flex flex-wrap gap-2">
								<Button
									type="button"
									variant="destructive"
									size="sm"
									onclick={() => revoke(token)}
								>
									{m.tokens_revoke_yes()}
								</Button>
								<Button
									type="button"
									variant="secondary"
									size="sm"
									onclick={() => (confirming = null)}
								>
									{m.tokens_cancel()}
								</Button>
							</div>
						{/if}
					</div>
					{#if token.state === 'active' && confirming !== token.id}
						<Button
							type="button"
							variant="secondary"
							size="sm"
							aria-label={m.tokens_revoke_named({ name: token.name })}
							onclick={() => (confirming = token.id)}
						>
							{m.tokens_revoke()}
						</Button>
					{/if}
				</li>
			{/each}
		</ul>
		<p class="mt-2 text-sm text-muted-foreground">{m.tokens_kept_note()}</p>
	{/if}
</section>
