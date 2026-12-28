<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import CircleCheckIcon from '@lucide/svelte/icons/circle-check';
	import PlayIcon from '@lucide/svelte/icons/play';
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import {
		browserZone,
		formatNextBackup,
		formatZoneOf,
		serverZoneOf,
		zoneFromLabel
	} from '#lib/admin/serverzone.ts';
	import { api } from '#lib/api/index.ts';
	import type { AdminSettings } from '#lib/api/types.ts';
	import { ApiError } from '#lib/api/client.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import Switch from '#lib/components/ui/switch/switch.svelte';
	import { pending, type PendingSource } from '#lib/forms/pending.svelte.ts';
	import { formatBytes, formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { weekdayName } from '#lib/admin/journal-backup.ts';
	import {
		backupDocUrl,
		backupErrorText,
		draftOf,
		scheduleChanges,
		scheduleRequest,
		validateSchedule,
		type ScheduleField
	} from '#lib/serverbackup/rules.ts';
	import type { BackupState } from '#lib/serverbackup/types.ts';

	/*
	 * "Automatic backup": off by default. Nothing is sent as it is typed:
	 * every change goes through the "Save" bar of the shell, and leaving with
	 * changes asks first (the leave dialog), like the other settings pages.
	 * The folder is the server's own and is only shown, with its free room
	 * and, when it is on the data disk, the warning and where to read what to
	 * do. The passphrase is never shown: "set" or not, and a field to change it.
	 * 1.8 (#94): the box "without a passphrase" is a draft like the rest:
	 * ticked, the field is greyed, the saved passphrase is erased when the
	 * form is saved (the warning says so), and the folder's backups are
	 * written with the key in the clear.
	 */
	let {
		state: backup,
		onstate,
		settings = null,
		register = (source) => pending.register(source)
	}: {
		state: BackupState;
		/** 1.15 (#168): the server's settings, for the zone the next backup is written in (the page reads them). */
		settings?: AdminSettings | null;
		/** The server's state after a save or a launch: the page keeps it. */
		onstate: (state: BackupState) => void;
		/** Where the pending changes are declared: the page's group (it has two forms), the save bar by default. */
		register?: (source: PendingSource) => () => void;
	} = $props();

	const locale = getLocale();
	const saved = $derived(backup.schedule);
	let draft = $state(untrack(() => draftOf(backup.schedule)));
	let errors = $state<Partial<Record<ScheduleField, string>>>({});
	let note = $state<string | null>(null);
	let starting = $state(false);

	/**
	 * The zone the next backup is written in: the server's own, never the
	 * browser's. From the settings (a name that has the changes of time), else
	 * from the label of the schedule.
	 */
	const nextZone = $derived.by(() => {
		const zone = settings ? serverZoneOf(settings, browserZone()) : null;
		return (zone ? formatZoneOf(zone) : null) ?? zoneFromLabel(saved.time_zone);
	});
	const count = $derived(scheduleChanges(draft, saved));
	const running = $derived(backup.running !== null);
	const folderBad = $derived(backup.folder.problem !== '');
	const runBlock = $derived(
		count > 0
			? m.backup_auto_run_needs_save()
			: !saved.passphrase_set && !saved.no_passphrase
				? m.backup_auto_run_needs_passphrase()
				: null
	);

	/** The saved schedule arrived again (a save, a reload): the form shows it. */
	function load() {
		draft = draftOf(backup.schedule);
		errors = {};
		note = null;
	}

	function problemText(field: ScheduleField, reason: string): string {
		if (field === 'keep') return m.backup_err_keep();
		if (field === 'time') return m.backup_err_time();
		return reason === 'required'
			? m.backup_err_passphrase_required()
			: m.my_data_err_too_short();
	}

	async function save() {
		const found = validateSchedule(draft, saved);
		errors = Object.fromEntries(
			Object.entries(found).map(([field, reason]) => [
				field,
				problemText(field as ScheduleField, reason)
			])
		);
		note = null;
		if (Object.keys(found).length > 0) {
			pending.nudge();
			throw new Error('invalid');
		}
		try {
			const state = await api.serverBackup.saveSchedule(scheduleRequest(draft));
			onstate(state);
			load();
			toast.success(m.backup_auto_saved());
		} catch (error) {
			if (error instanceof ApiError) {
				if (error.code === 'invalid_keep') errors = { keep: m.backup_err_keep() };
				else if (error.code === 'invalid_schedule') errors = { time: m.backup_err_time() };
				else if (error.code === 'passphrase_required')
					errors = { passphrase: m.backup_err_passphrase_required() };
				else if (error.code === 'passphrase_too_short')
					errors = { passphrase: m.my_data_err_too_short() };
				else if (error.code === 'backup_folder_unusable')
					note = m.backup_err_folder_unusable();
				else if (error.code === 'vault_locked') note = m.backup_err_vault_locked();
				else if (error.code !== 'cancelled') note = m.err_generic();
			}
			pending.nudge();
			throw error;
		}
	}

	$effect(() =>
		register({
			get count() {
				return count;
			},
			save,
			discard: load
		})
	);

	async function runNow() {
		starting = true;
		note = null;
		try {
			onstate(await api.serverBackup.run());
			toast.success(m.backup_auto_run_started());
		} catch (error) {
			if (error instanceof ApiError && error.code === 'backup_running') {
				// Calm: it is already running, the page shows its progress.
				note = m.backup_download_running_note();
			} else if (error instanceof ApiError && error.code !== 'cancelled') {
				note = backupErrorText(error.code);
			}
		} finally {
			starting = false;
		}
	}

	const field =
		'h-10 w-full rounded-md border border-input bg-secondary px-2 text-base outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 disabled:cursor-not-allowed disabled:opacity-60 pointer-coarse:h-11';

	const last = $derived(backup.last);

	/*
	 * What the line says is what will be true once "Save" is pressed, not only
	 * what is saved: the box ticked, "without a passphrase"; the box cleared
	 * with nothing typed on a folder that had none, "not set yet".
	 */
	const passphraseState = $derived(
		draft.noPassphrase
			? m.backup_no_passphrase_state()
			: draft.passphrase.trim() !== '' || (saved.passphrase_set && !saved.no_passphrase)
				? m.backup_auto_passphrase_state_set()
				: m.backup_auto_passphrase_state_unset()
	);
</script>

<section class="flex flex-col gap-4" aria-labelledby="backup-auto-title" data-backup-auto>
	<div>
		<h3 id="backup-auto-title" class="text-lg font-semibold">{m.backup_auto_title()}</h3>
		<p class="text-muted-foreground" data-backup-auto-text>
			{draft.noPassphrase ? m.backup_auto_text_clear() : m.backup_auto_text()}
		</p>
	</div>

	<form
		class="flex max-w-xl flex-col gap-4"
		novalidate
		onsubmit={(event) => event.preventDefault()}
	>
		<div class="flex items-center gap-3">
			<Switch bind:checked={draft.enabled} aria-labelledby="backup-auto-switch" />
			<span id="backup-auto-switch" class="font-semibold">{m.backup_auto_switch()}</span>
		</div>

		<div class="grid gap-4 sm:grid-cols-3">
			<label class="flex flex-col gap-1 text-sm font-medium">
				{m.backup_auto_frequency()}
				<select class={field} bind:value={draft.frequency} data-backup-frequency>
					<option value="daily">{m.backup_auto_daily()}</option>
					<option value="weekly">{m.backup_auto_weekly()}</option>
				</select>
			</label>
			{#if draft.frequency === 'weekly'}
				<label class="flex flex-col gap-1 text-sm font-medium">
					{m.backup_auto_weekday()}
					<select class={field} bind:value={draft.weekday} data-backup-weekday>
						{#each [1, 2, 3, 4, 5, 6, 0] as day (day)}
							<option value={day}>{weekdayName(day, locale)}</option>
						{/each}
					</select>
				</label>
			{/if}
			<div class="flex flex-col gap-1 text-sm font-medium">
				<label for="backup-auto-time">{m.backup_auto_time()}</label>
				<input
					id="backup-auto-time"
					type="time"
					class={field}
					bind:value={draft.time}
					aria-invalid={errors.time ? 'true' : undefined}
					aria-describedby="backup-auto-zone{errors.time
						? ' backup-auto-time-error'
						: ''}"
					data-backup-time
				/>
				{#if errors.time}
					<p id="backup-auto-time-error" role="alert" class="text-sm text-destructive">
						{errors.time}
					</p>
				{/if}
			</div>
		</div>
		<p id="backup-auto-zone" class="-mt-2 text-sm text-muted-foreground" data-backup-zone>
			{m.backup_auto_zone({ zone: saved.time_zone })}
			{#if settings?.timeZone !== undefined || saved.next_at !== undefined}
				<a
					href="{resolve('/(app)/admin/about')}#server-time"
					class="font-semibold text-primary-ink underline underline-offset-2 hover:no-underline"
					data-backup-zone-change
				>
					{m.backup_auto_zone_change()}
				</a>
			{/if}
		</p>
		{#if saved.enabled && saved.next_at}
			<p class="-mt-2 text-sm" data-backup-next>
				{m.backup_auto_next({ date: formatNextBackup(saved.next_at, nextZone, locale) })}
			</p>
		{/if}

		<Field
			id="backup-auto-keep"
			label={m.backup_auto_keep()}
			hint={m.backup_auto_keep_hint()}
			bind:value={draft.keep}
			error={errors.keep ?? null}
			inputmode="numeric"
			autocomplete="off"
			class="max-w-48"
			oninput={() => delete errors.keep}
		/>

		<div class="flex flex-col gap-2">
			<p class="text-sm" data-backup-passphrase-state>
				{passphraseState}
			</p>
			<Field
				id="backup-auto-passphrase"
				label={saved.passphrase_set
					? m.backup_auto_passphrase_new()
					: m.backup_auto_passphrase_first()}
				hint={draft.noPassphrase ? undefined : m.backup_auto_passphrase_hint()}
				bind:value={draft.passphrase}
				password
				autocomplete="new-password"
				error={errors.passphrase ?? null}
				disabled={draft.noPassphrase}
				oninput={() => delete errors.passphrase}
			/>
			<label class="flex cursor-pointer items-start gap-3 text-sm">
				<input
					type="checkbox"
					class="mt-1 size-4 accent-primary"
					checked={draft.noPassphrase}
					onchange={(event) => {
						draft.noPassphrase = event.currentTarget.checked;
						if (draft.noPassphrase) {
							draft.passphrase = '';
							delete errors.passphrase;
						}
					}}
					aria-describedby="backup-auto-open-warning"
					data-backup-auto-open
				/>
				<span class="font-medium">{m.backup_no_passphrase_option()}</span>
			</label>
			<div id="backup-auto-open-warning" role="status">
				{#if draft.noPassphrase}
					<div
						class="flex flex-col gap-2 rounded-lg bg-warning-soft p-3 text-sm"
						data-backup-auto-open-warning
					>
						<p class="flex items-start gap-2">
							<CircleAlertIcon
								class="mt-0.5 size-4 shrink-0 text-warning"
								aria-hidden="true"
							/>
							<span>{m.backup_no_passphrase_warning()}</span>
						</p>
						{#if saved.passphrase_set}
							<p data-backup-auto-open-erase>
								{m.backup_no_passphrase_schedule_erase()}
							</p>
						{/if}
					</div>
				{/if}
			</div>
		</div>
		{#if note}
			<p role="alert" class="text-sm text-destructive" data-backup-note>{note}</p>
		{/if}
	</form>

	<div class="flex max-w-xl flex-col gap-2 rounded-lg border border-border p-3 text-sm">
		<p class="font-semibold">{m.backup_auto_folder()}</p>
		<p class="flex flex-wrap items-baseline gap-x-3">
			<code class="font-mono break-all" data-backup-folder>{backup.folder.path}</code>
			<span class="text-muted-foreground tabular-nums">
				{m.backup_auto_folder_free({ size: formatBytes(backup.folder.free_bytes, locale) })}
			</span>
		</p>
		{#if backup.folder.problem === 'missing'}
			<p role="alert" class="text-destructive" data-backup-folder-problem>
				{m.backup_auto_folder_missing()}
			</p>
		{:else if backup.folder.problem === 'not_writable'}
			<p role="alert" class="text-destructive" data-backup-folder-problem>
				{m.backup_auto_folder_not_writable()}
			</p>
		{/if}
		{#if backup.folder.same_disk_as_data}
			<p class="flex items-start gap-2 rounded-md bg-warning-soft p-2" data-backup-same-disk>
				<CircleAlertIcon class="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
				<span>
					{m.backup_auto_same_disk()}
					<!-- eslint-disable svelte/no-navigation-without-resolve -- an address on GitHub, not a route -->
					<a
						class="font-semibold text-primary-ink underline"
						href={backupDocUrl()}
						target="_blank"
						rel="noopener noreferrer"
					>
						{m.backup_auto_doc_link()}
					</a>
					<!-- eslint-enable svelte/no-navigation-without-resolve -->
				</span>
			</p>
		{/if}
	</div>

	<div class="flex flex-wrap items-center gap-3">
		<Button
			type="button"
			variant="secondary"
			disabled={running || folderBad || runBlock !== null}
			loading={starting}
			aria-describedby={runBlock ? 'backup-auto-run-hint' : undefined}
			onclick={runNow}
			data-backup-run
		>
			<PlayIcon aria-hidden="true" />
			{starting ? m.backup_auto_run_busy() : m.backup_auto_run()}
		</Button>
		{#if runBlock}
			<p id="backup-auto-run-hint" class="text-sm text-muted-foreground">{runBlock}</p>
		{/if}
	</div>

	<div class="max-w-xl rounded-lg border border-border p-3 text-sm" data-backup-last>
		<p class="font-semibold">{m.backup_last_title()}</p>
		{#if last === null}
			<p class="mt-1 text-muted-foreground">{m.backup_last_none()}</p>
		{:else}
			<p class="mt-1 flex flex-wrap items-center gap-x-2">
				{#if last.ok}
					<CircleCheckIcon class="size-4 text-success" aria-hidden="true" />
					<span class="font-semibold" data-backup-last-state="ok">
						{m.backup_last_ok()}
					</span>
				{:else}
					<CircleAlertIcon class="size-4 text-destructive" aria-hidden="true" />
					<span class="font-semibold text-destructive" data-backup-last-state="failed">
						{m.backup_last_failed()}
					</span>
				{/if}
				<span class="text-muted-foreground">
					{formatExactDate(new Date(last.at), locale)}
				</span>
			</p>
			{#if last.ok}
				<p class="mt-1 text-muted-foreground tabular-nums">
					{m.backup_last_size({
						name: last.name,
						size: formatBytes(last.size, locale),
						seconds: Math.max(1, Math.round(last.duration_ms / 1000))
					})}
				</p>
			{:else if last.error}
				<p class="mt-1" data-backup-last-error>{backupErrorText(last.error.code)}</p>
			{/if}
			{#if last.missing > 0}
				<p class="mt-1 text-warning" data-backup-last-missing>
					{m.backup_last_missing({ count: last.missing })}
				</p>
			{/if}
		{/if}
	</div>
</section>
