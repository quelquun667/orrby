<!-- Administration > Security, everyone's API tokens (#276), with their revocation. #276 never turns the tab on: #275 does; the panel works as soon as it shows. This file belongs to #276 alone. -->
<script lang="ts">
	import { toast } from 'svelte-sonner';
	import { api } from '#lib/api/index.ts';
	import type { AdminApiToken } from '#lib/api/types.ts';
	import {
		scopeLabel,
		sortTokens,
		stateLabel,
		tokenDates
	} from '#lib/components/account/token-view.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { formatRelativeTime } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	const locale = getLocale();

	let tokens = $state<AdminApiToken[] | null>(null);
	let failed = $state(false);
	let confirming = $state<number | null>(null);

	async function load() {
		failed = false;
		try {
			tokens = (await api.teams.tokens.listAll()).tokens;
		} catch {
			failed = true;
		}
	}
	void load();

	async function revoke(token: AdminApiToken) {
		try {
			await api.teams.tokens.revokeAny(token.id);
			confirming = null;
			toast.success(m.tokens_revoked_toast());
			await load();
		} catch {
			toast.error(m.tokens_revoke_failed());
		}
	}

	function lastUsed(token: AdminApiToken): string {
		return token.lastUsedAt
			? formatRelativeTime(new Date(token.lastUsedAt), new Date(), locale)
			: m.tokens_never_used();
	}

	const sorted = $derived(tokens ? sortTokens(tokens) : []);
</script>

{#snippet actions(token: AdminApiToken)}
	{#if confirming === token.id}
		<div class="flex flex-col gap-2">
			<p role="alert">{m.tokens_revoke_confirm({ name: token.name })}</p>
			<div class="flex flex-wrap gap-2">
				<Button type="button" variant="destructive" size="sm" onclick={() => revoke(token)}>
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
		</div>
	{:else if token.state === 'active'}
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
{/snippet}

<section
	aria-labelledby="security-tokens-title"
	class="rounded-xl border border-border-strong bg-card p-4 md:p-5"
>
	<h2 id="security-tokens-title" class="font-semibold">{m.tokens_admin_title()}</h2>
	<p class="text-muted-foreground">{m.tokens_admin_intro()}</p>

	{#if failed}
		<p class="mt-3 text-destructive">{m.tokens_load_failed()}</p>
		<Button type="button" variant="secondary" class="mt-2" onclick={load}>
			{m.tokens_retry()}
		</Button>
	{:else if tokens === null}
		<Skeleton class="mt-3 h-24 w-full" />
	{:else if sorted.length === 0}
		<p class="mt-3 text-muted-foreground">{m.tokens_admin_empty()}</p>
	{:else}
		<!-- Phone: one card per token. -->
		<ul class="mt-3 flex flex-col divide-y divide-border md:hidden">
			{#each sorted as token (token.id)}
				<li class="flex flex-col gap-1 py-3">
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
					<p>{m.tokens_owner({ name: token.user.username })}</p>
					<p class="text-muted-foreground">{tokenDates(token, locale)}</p>
					<p class="text-muted-foreground">
						{token.lastUsedAt
							? m.tokens_last_used({ when: lastUsed(token) })
							: m.tokens_never_used()}
					</p>
					<div class="mt-1">{@render actions(token)}</div>
				</li>
			{/each}
		</ul>
		<!-- Desktop: a table. -->
		<div class="mt-3 hidden overflow-x-auto md:block">
			<table class="w-full text-left">
				<thead class="text-sm text-muted-foreground">
					<tr class="border-b border-border">
						<th scope="col" class="py-2 pr-3 font-semibold">
							{m.tokens_col_account()}
						</th>
						<th scope="col" class="py-2 pr-3 font-semibold">{m.tokens_col_name()}</th>
						<th scope="col" class="py-2 pr-3 font-semibold">{m.tokens_col_scope()}</th>
						<th scope="col" class="py-2 pr-3 font-semibold">{m.tokens_col_state()}</th>
						<th scope="col" class="py-2 pr-3 font-semibold">{m.tokens_col_dates()}</th>
						<th scope="col" class="py-2 pr-3 font-semibold">
							{m.tokens_col_last_used()}
						</th>
						<th scope="col" class="py-2">
							<span class="sr-only">{m.tokens_col_actions()}</span>
						</th>
					</tr>
				</thead>
				<tbody>
					{#each sorted as token (token.id)}
						<tr class="border-b border-border align-top last:border-0">
							<td class="py-2 pr-3">{token.user.username}</td>
							<td class="py-2 pr-3 font-semibold break-words">{token.name}</td>
							<td class="py-2 pr-3">{scopeLabel(token.scope)}</td>
							<td
								class={token.state === 'active'
									? 'py-2 pr-3 font-semibold text-primary'
									: 'py-2 pr-3 text-muted-foreground'}
							>
								{stateLabel(token.state)}
							</td>
							<td class="py-2 pr-3 text-muted-foreground">
								{tokenDates(token, locale)}
							</td>
							<td class="py-2 pr-3 text-muted-foreground">{lastUsed(token)}</td>
							<td class="py-2 text-right">{@render actions(token)}</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
		<p class="mt-2 text-sm text-muted-foreground">{m.tokens_kept_note()}</p>
	{/if}
</section>
