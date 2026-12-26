<script lang="ts">
	import { onDestroy, onMount } from 'svelte';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import {
		api,
		ApiError,
		type DirectoryHeldSync,
		type EntraProblem,
		type EntraStatus,
		type LdapStatus
	} from '#lib/api/index.ts';
	import { textOf } from '#lib/addons/text.ts';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { problemText } from '#lib/directory/entra.ts';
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
	/*
	 * 1.11.0: `addon="entra"` reads the Entra ID component instead (its sync
	 * answers 202 and runs on, so the status is read again every 2 s while
	 * `running`), and a first sync held for a tenant is shown as a preview,
	 * "What will happen", with "Apply".
	 */
	let { dirty = false, addon = 'ldap' }: { dirty?: boolean; addon?: 'ldap' | 'entra' } = $props();
	const isEntra = $derived(addon === 'entra');
	const POLL_MS = 2000;

	let status = $state.raw<LdapStatus | EntraStatus | null>(null);
	let held = $state.raw<DirectoryHeldSync | null>(null);
	let failed = $state(false);
	let working = $state(false);
	let seeing = $state(false);
	let confirming = $state(false);

	async function load() {
		try {
			const [next, heldNow] = await Promise.all([
				addon === 'entra' ? api.directory.entraStatus() : api.directory.ldapStatus(),
				api.directory.heldSync()
			]);
			status = next;
			// A sync held for the other directory is not this one's to apply.
			held = heldNow && (heldNow.kind ?? 'ldap') === addon ? heldNow : null;
			failed = false;
		} catch {
			failed = true;
		}
	}
	onMount(() => void load());

	// The sync of Entra ID runs on after its 202: read again until it is done.
	let timer: ReturnType<typeof setTimeout> | undefined;
	$effect(() => {
		clearTimeout(timer);
		// `status` is read so that each answer, even a `running` after a `running`, sets the next read.
		if (isEntra && status !== null && running) timer = setTimeout(() => void load(), POLL_MS);
		return () => clearTimeout(timer);
	});
	onDestroy(() => clearTimeout(timer));
	const running = $derived(status !== null && 'running' in status && status.running);

	async function syncNow() {
		working = true;
		try {
			if (isEntra) {
				await api.directory.entraSync();
				toast.success(m.addon_entra_sync_started());
			} else {
				await api.directory.syncNow();
				toast.success(m.addon_ldap_sync_started());
			}
		} catch (e) {
			toast.error(
				e instanceof ApiError &&
					(e.code === 'addon_ldap_sync_running' || e.code === 'addon_entra_sync_running')
					? m.addon_ldap_sync_busy()
					: e instanceof ApiError && e.code === 'addon_entra_not_configured'
						? m.addon_entra_sync_not_configured()
						: e instanceof ApiError && e.code === 'addon_entra_secret_expired'
							? problemText('entra_secret_expired')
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
						: e instanceof ApiError && e.code === 'conflict_directory_removed'
							? m.conflict_directory_removed()
							: m.addon_ldap_sync_error()
			);
		} finally {
			await load();
			working = false;
		}
	}

	const when = (iso: string) => formatExactDate(new Date(iso), getLocale());
	const first = $derived(held?.report.heldFor[0] ?? 'disable');
	// `first` comes last in the list (B-B10): look for it, never read the head.
	const preview = $derived(held?.report.heldFor.includes('first') === true);
	const entraStatus = $derived(status !== null && 'groups' in status ? status : null);
	const errorText = (key: string) =>
		isEntra
			? problemText(key as EntraProblem, {
					time: entraStatus?.retryAt ? when(entraStatus.retryAt) : undefined
				})
			: textOf(key, key);
</script>

<!-- 1.13.0: a card of its own on the page of the component, with its anchor (`#synchronisation`). -->
<section
	id="synchronisation"
	class="flex scroll-mt-4 flex-col gap-3 rounded-lg border border-border bg-card p-4 md:p-6"
	aria-labelledby="directory-sync-title"
	data-sync
>
	<div class="flex flex-wrap items-center justify-between gap-3">
		<h3 id="directory-sync-title" class="text-lg font-semibold">{m.addon_ldap_sync_title()}</h3>
		<Button
			type="button"
			variant="secondary"
			size="sm"
			loading={working || running}
			disabled={dirty || working || running}
			onclick={syncNow}
		>
			{working || running ? m.addon_ldap_sync_running() : m.addon_ldap_sync_now()}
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

		{#if entraStatus?.lastError}
			<p
				role="alert"
				class="flex items-start gap-2 rounded-md bg-warning-soft p-3 text-sm"
				data-last-error
			>
				<TriangleAlertIcon class="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
				{m.addon_entra_sync_last_error({ reason: errorText(entraStatus.lastError) })}
			</p>
		{/if}

		{#if held && preview}
			<div
				role="status"
				class="flex flex-col gap-2 rounded-md border border-primary/40 bg-primary-soft p-3 text-sm"
				data-preview
			>
				<p class="font-semibold">{m.addon_entra_first_title()}</p>
				<p>{m.addon_entra_first_text({ date: when(held.heldAt) })}</p>
				<ul class="list-inside list-disc" data-preview-counts>
					<li>{m.addon_entra_first_created({ count: held.report.created })}</li>
					<li>{m.addon_entra_first_conflicts({ count: held.report.conflicts })}</li>
					<li>{m.addon_entra_first_admins({ count: held.report.adminsGranted })}</li>
					<li>{m.addon_entra_first_groups({ count: held.report.groupsCreated })}</li>
					<li>
						{m.addon_entra_first_guests({ count: entraStatus?.guestsSkipped ?? 0 })}
					</li>
				</ul>
				<div>
					<Button
						type="button"
						size="sm"
						disabled={working}
						data-preview-apply
						onclick={() => (confirming = true)}
					>
						{m.addon_entra_first_apply()}
					</Button>
				</div>
			</div>
		{:else if held}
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
				<p>
					{isEntra
						? m.addon_entra_held_text({ date: when(held.heldAt) })
						: m.addon_ldap_held_text({ date: when(held.heldAt) })}
				</p>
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

		{#if !status.report?.held && (status.report?.conflicts ?? 0) > 0}
			<p class="text-sm">
				<a
					href={resolve('/(app)/admin/directory')}
					class="font-semibold text-primary-ink underline"
				>
					{m.addon_ldap_conflicts_link({ count: status.report?.conflicts ?? 0 })}
				</a>
			</p>
		{/if}

		{#if entraStatus && (entraStatus.groups.length > 0 || entraStatus.adminGroup)}
			<div data-groups-read>
				<h6 class="mb-1 text-sm font-semibold">{m.addon_entra_groups_read_title()}</h6>
				<ul class="flex flex-col gap-0.5 text-sm">
					{#if entraStatus.adminGroup}
						<li data-admin-group>
							{m.addon_entra_admin_group_read({
								name: entraStatus.adminGroup.name || entraStatus.adminGroup.id
							})}
							·
							{m.addon_entra_groups_read_line({
								count: entraStatus.adminGroup.people
							})}
						</li>
					{/if}
					{#each entraStatus.groups as group (group.id)}
						<li>
							{group.name} ·
							{#if group.missing}
								<span class="text-destructive">
									{m.addon_entra_groups_read_missing()}
								</span>
							{:else}
								{m.addon_entra_groups_read_line({ count: group.people })}
							{/if}
						</li>
					{/each}
				</ul>
			</div>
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
									{errorText(run.error)}
								</span>
							{:else}
								<span class="font-semibold">
									{run.report.held
										? m.addon_ldap_run_held()
										: m.addon_ldap_run_ok()}
								</span>
								<span class="text-muted-foreground">
									{#if 'heldFor' in run.report && run.report.heldFor.includes('first')}
										<!-- The first sync of a tenant waits for the approval: no brake, nobody to disable. -->
										{m.addon_entra_run_first()}
									{:else if run.report.held}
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
				<Dialog.Title>
					{preview
						? m.addon_entra_first_confirm_title()
						: m.addon_ldap_held_confirm_title()}
				</Dialog.Title>
				<Dialog.Description>
					{preview
						? m.addon_entra_first_confirm_text()
						: m.addon_ldap_held_confirm_text({ count: held?.report.wouldDisable ?? 0 })}
				</Dialog.Description>
			</Dialog.Header>
			<Dialog.Footer>
				<Dialog.Close type="button" class={buttonVariants({ variant: 'secondary' })}>
					{m.action_cancel()}
				</Dialog.Close>
				<Button type="submit" variant={preview ? 'primary' : 'destructive'}>
					{preview ? m.addon_entra_first_apply() : m.addon_ldap_held_apply()}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>
