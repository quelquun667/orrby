<script lang="ts">
	import ShieldCheckIcon from '@lucide/svelte/icons/shield-check';
	import ShieldIcon from '@lucide/svelte/icons/shield';
	import { api } from '#lib/api/index.ts';
	import type { TwoFactorStatus } from '#lib/api/types.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import AccountPassword from '#lib/components/account/AccountPassword.svelte';
	import MyData from '#lib/account/data/MyData.svelte';
	import AccountCalendarSync from '#lib/components/account/AccountCalendarSync.svelte';
	import AccountDrive from '#lib/components/account/AccountDrive.svelte';
	import AccountSso from '#lib/components/account/AccountSso.svelte';
	import AccountTokens from '#lib/components/account/AccountTokens.svelte';
	import TwoFactorDialog, {
		type TwoFactorMode
	} from '#lib/components/account/TwoFactorDialog.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The person's own account: for now, their two-step sign-in. Each action
	 * opens its dialog (TwoFactorDialog); the status is read again after it.
	 */
	let status = $state<TwoFactorStatus | null>(null);
	let failed = $state(false);
	let dialogOpen = $state(false);
	let mode = $state<TwoFactorMode>('setup');
	const locale = getLocale();

	async function load() {
		failed = false;
		try {
			status = await api.twoFactorStatus();
		} catch {
			failed = true;
		}
	}
	void load();

	function openDialog(next: TwoFactorMode) {
		mode = next;
		dialogOpen = true;
	}
</script>

<svelte:head>
	<title>{m.account_page_title()}</title>
</svelte:head>

<div class="mx-auto w-full max-w-2xl p-4 md:p-6">
	<h1 class="text-xl font-bold">{m.account_title()}</h1>
	<p class="text-muted-foreground">
		{m.account_intro({ name: session.user?.username ?? '' })}
	</p>

	<section
		aria-labelledby="twofa-title"
		class="mt-6 rounded-xl border border-border-strong bg-card p-4 md:p-5"
	>
		<div class="flex flex-wrap items-start justify-between gap-3">
			<div class="flex items-start gap-3">
				{#if status?.enabled}
					<ShieldCheckIcon
						class="mt-0.5 size-5 shrink-0 text-primary"
						aria-hidden="true"
					/>
				{:else}
					<ShieldIcon
						class="mt-0.5 size-5 shrink-0 text-muted-foreground"
						aria-hidden="true"
					/>
				{/if}
				<div>
					<h2 id="twofa-title" class="font-semibold">{m.twofa_title()}</h2>
					{#if status}
						<p
							class={status.enabled
								? 'font-semibold text-primary'
								: 'text-muted-foreground'}
						>
							{status.enabled && status.enabledAt
								? m.twofa_on_since({
										date: formatExactDate(new Date(status.enabledAt), locale)
									})
								: status.enabled
									? m.twofa_status_on()
									: m.twofa_status_off()}
						</p>
					{/if}
				</div>
			</div>
			{#if status?.available && !status.enabled}
				<Button onclick={() => openDialog('setup')}>{m.twofa_turn_on()}</Button>
			{/if}
		</div>

		<p class="mt-3 text-sm text-muted-foreground">{m.twofa_intro()}</p>

		{#if failed}
			<p role="alert" class="mt-3 text-sm text-destructive">{m.err_generic()}</p>
		{:else if !status}
			<Skeleton class="mt-3 h-10 w-full" />
		{:else if !status.available}
			<p class="mt-3 text-sm">{m.twofa_unavailable()}</p>
		{:else if status.enabled}
			<p class="mt-3 text-sm">
				{m.twofa_codes_left({ count: status.recoveryCodesLeft ?? 0 })}
			</p>
			<div class="mt-3 flex flex-wrap gap-2">
				<Button variant="secondary" onclick={() => openDialog('codes')}>
					{m.twofa_new_codes()}
				</Button>
				<Button
					variant="ghost"
					class="text-destructive"
					onclick={() => openDialog('disable')}
				>
					{m.twofa_turn_off()}
				</Button>
			</div>
		{/if}
	</section>

	<!-- v0.7: single sign-on, linked by the person (plan §1.7.5); shown when it is on. -->
	<AccountSso />

	<!-- v0.6: one's own password (#275), then one's API tokens (#276), each in its own file. -->
	<AccountPassword />

	<AccountTokens />
	<!-- #279: mounting Orrby as a drive, with a token. -->
	<AccountDrive />
	<!-- 1.6 (#68): the same for the calendar and the reminders (CalDAV). -->
	<AccountCalendarSync />
	<!-- 1.3 (#8, #22): export and import of one's data. -->
	<MyData />
</div>

<TwoFactorDialog bind:open={dialogOpen} {mode} ondone={load} />
