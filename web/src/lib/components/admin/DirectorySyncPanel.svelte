<script lang="ts">
	import { onMount } from 'svelte';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import { api, ApiError, type DirectoryHeldSync, type LdapStatus } from '#lib/api/index.ts';
	import { textOf } from '#lib/addons/text.ts';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The synchronization of the directory (#306), under its settings: the last
	 * sync, "Sync now", the banner after three failures in a row, the names
	 * waiting in "To link", and the sync the brake held ("37 accounts would be
	 * disabled") with "See" and "Apply anyway". The held sync is kept by the
	 * core (GET /admin/directory/sync/held), not by the component; "Apply
	 * anyway" sends the date of the one the administrator saw, and a newer one
	 * (409 `conflict_stale`) must be read again. These are actions of their
	 * own, sent at once: only the settings go through the page's "Save" bar,
	 * so "Sync now" waits while the settings differ from the saved ones
	 * (`dirty`).
	 */
	let { dirty = false }: { dirty?: boolean } = $props();

	let status = $state.raw<LdapStatus | null>(null);
	let held = $state.raw<DirectoryHeldSync | null>(null);
	let failed = $state(false);
	let working = $state(false);
	let seeing = $state(false);
	let confirming = $state(false);

	async function load() {
		try {
			[status, held] = await Promise.all([
				api.directory.ldapStatus(),
				api.directory.heldSync()
			]);
			failed = false;
		} catch {
			failed = true;
		}
	}
	onMount(() => void load());

	async function syncNow() {
		working = true;
		try {
			await api.directory.syncNow();
			toast.success(m.addon_ldap_sync_started());
		} catch (e) {
			toast.error(
				e instanceof ApiError && e.code === 'addon_ldap_sync_running'
					? m.addon_ldap_sync_busy()
					: m.addon_ldap_sync_error()
			);
		} finally {
			// A failed sync is counted by the component: read the status either way.
			await load();
			working = false;
		}
	}

	async function apply() {
		confirming = false;
		if (!held) return;
		working = true;
		try {
			await api.directory.applyHeld(held.heldAt);
			toast.success(m.addon_ldap_held_applied());
		} catch (e) {
			toast.error(
				e instanceof ApiError && e.code === 'cancelled'
					? m.confirm_cancelled_note()
					: e instanceof ApiError &&
						  (e.code === 'conflict_stale' || e.code === 'not_found')
						? m.addon_ldap_held_stale()
						: m.addon_ldap_sync_error()
			);
		} finally {
			await load();
			working = false;
		}
	}

	const when = (iso: string) => formatExactDate(new Date(iso), getLocale());
	const first = $derived(held?.report.heldFor[0] ?? 'disable');
</script>

<section
	class="flex flex-col gap-3 border-t border-border pt-4"
	aria-labelledby="directory-sync-title"
	data-sync
>
	<div class="flex flex-wrap items-center justify-between gap-3">
		<h5 id="directory-sync-title" class="font-semibold">{m.addon_ldap_sync_title()}</h5>
		<Button
			type="button"
			variant="secondary"
			size="sm"
			loading={working}
			disabled={dirty || working}
			onclick={syncNow}
		>
			{working ? m.addon_ldap_sync_running() : m.addon_ldap_sync_now()}
		</Button>
	</div>
	{#if dirty}
		<p class="text-sm text-muted-foreground">{m.addon_ldap_sync_save_first()}</p>
	{/if}

	{#if failed}
		<p role="alert" class="text-sm text-destructive">{m.addon_ldap_status_error()}</p>
	{:else if status}
		{#if status.failures >= 3}
			<p
				role="alert"
				class="flex items-start gap-2 rounded-md bg-warning-soft p-3 text-sm"
				data-failures
			>
				<TriangleAlertIcon class="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
				{m.addon_ldap_failures({ count: status.failures })}
			</p>
		{/if}

		{#if held}
			<div
				role="status"
				class="flex flex-col gap-2 rounded-md border border-warning/40 bg-warning-soft p-3 text-sm"
				data-held
			>
				<p class="flex items-start gap-2 font-semibold">
					<TriangleAlertIcon
						class="mt-0.5 size-4 shrink-0 text-warning"
						aria-hidden="true"
					/>
					{#if first === 'empty'}
						{m.addon_ldap_held_none()}
					{:else if first === 'invalid'}
						{m.addon_ldap_held_invalid()}
					{:else if first === 'admins'}
						{m.addon_ldap_held_admins()}
					{:else}
						{m.addon_ldap_held_title({ count: held.report.wouldDisable })}
					{/if}
				</p>
				<p>{m.addon_ldap_held_text({ date: when(held.heldAt) })}</p>
				{#if seeing}
					<ul class="list-inside list-disc" data-held-counts>
						<li>
							{m.addon_ldap_held_count_disable({ count: held.report.wouldDisable })}
						</li>
						<li>
							{m.addon_ldap_held_count_members({ count: held.report.membersRemoved })}
						</li>
						<li>{m.addon_ldap_held_count_rejected({ count: held.report.rejected })}</li>
						<li>
							{m.addon_ldap_held_count_admins({ count: held.report.adminsGranted })}
						</li>
					</ul>
				{/if}
				<div class="flex flex-wrap gap-2">
					<Button
						type="button"
						variant="secondary"
						size="sm"
						aria-expanded={seeing}
						onclick={() => (seeing = !seeing)}
					>
						{seeing ? m.addon_ldap_held_hide() : m.addon_ldap_held_see()}
					</Button>
					<Button
						type="button"
						variant="destructive"
						size="sm"
						disabled={working}
						onclick={() => (confirming = true)}
					>
						{m.addon_ldap_held_apply()}
					</Button>
				</div>
			</div>
		{/if}

		{#if (status.report?.conflicts ?? 0) > 0}
			<p class="text-sm">
				<a
					href={resolve('/(app)/admin/directory')}
					class="font-semibold text-primary-ink underline"
				>
					{m.addon_ldap_conflicts_link({ count: status.report?.conflicts ?? 0 })}
				</a>
			</p>
		{/if}

		<div data-last-sync>
			<h6 class="mb-1 text-sm font-semibold">{m.addon_ldap_history_title()}</h6>
			{#if status.history.length === 0}
				<p class="text-sm text-muted-foreground">{m.addon_ldap_history_empty()}</p>
			{:else}
				<ul class="flex flex-col gap-1" data-history>
					{#each status.history as run, i (`${run.at}-${i}`)}
						<li
							class="flex flex-col gap-0.5 text-sm sm:flex-row sm:items-baseline sm:gap-3"
							data-run
						>
							<span class="text-muted-foreground tabular-nums">{when(run.at)}</span>
							{#if run.report === null}
								<span class="font-semibold text-destructive">
									{textOf(run.error, run.error)}
								</span>
							{:else}
								<span class="font-semibold">
									{run.report.held
										? m.addon_ldap_run_held()
										: m.addon_ldap_run_ok()}
								</span>
								<span class="text-muted-foreground">
									{#if run.report.held}
										<!-- Nothing was changed: say what the brake held, not "0 disabled". -->
										{m.addon_ldap_held_count_disable({
											count: run.report.wouldDisable
										})}
									{:else}
										{m.addon_ldap_run_counts({
											created: run.report.created,
											updated: run.report.updated,
											disabled: run.report.disabled,
											reenabled: run.report.reenabled
										})}
									{/if}
								</span>
							{/if}
						</li>
					{/each}
				</ul>
			{/if}
		</div>
	{/if}
</section>

<Dialog.Root bind:open={confirming}>
	<Dialog.Content onOpenAutoFocus={focusFirstControl}>
		<form
			class="grid gap-4"
			onsubmit={(event) => {
				event.preventDefault();
				void apply();
			}}
		>
			<Dialog.Header>
				<Dialog.Title>{m.addon_ldap_held_confirm_title()}</Dialog.Title>
				<Dialog.Description>
					{m.addon_ldap_held_confirm_text({ count: held?.report.wouldDisable ?? 0 })}
				</Dialog.Description>
			</Dialog.Header>
			<Dialog.Footer>
				<Dialog.Close type="button" class={buttonVariants({ variant: 'secondary' })}>
					{m.action_cancel()}
				</Dialog.Close>
				<Button type="submit" variant="destructive">{m.addon_ldap_held_apply()}</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
