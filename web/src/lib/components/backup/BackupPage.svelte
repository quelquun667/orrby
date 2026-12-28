<script lang="ts">
	import { onDestroy } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { browserZone, zoneNotice } from '#lib/admin/serverzone.ts';
	import { api, ApiError } from '#lib/api/index.ts';
	import type { AdminSettings } from '#lib/api/types.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import ArchiveList from '#lib/components/backup/ArchiveList.svelte';
	import BackupNow from '#lib/components/backup/BackupNow.svelte';
	import ProgressPanel from '#lib/components/backup/ProgressPanel.svelte';
	import OffsitePanel from '#lib/components/backup/OffsitePanel.svelte';
	import ServerZoneNotice from '#lib/components/admin/ServerZoneNotice.svelte';
	import SchedulePanel from '#lib/components/backup/SchedulePanel.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import SaveBar from '#lib/forms/SaveBar.svelte';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { POLL_MS, runningLabel, shouldPoll } from '#lib/serverbackup/rules.ts';
	import { createPendingGroup } from '#lib/serverbackup/pending-group.svelte.ts';
	import type { BackupState } from '#lib/serverbackup/types.ts';

	/*
	 * Administration > Backup (1.4, #23): "Back up now", the automatic backup
	 * with its settings and its last result, the files of the folder, and the
	 * progress of what runs. The page reads GET /admin/backup once, and again
	 * every 2 seconds only while a backup or an off-site copy runs (`shouldPoll`): it never turns
	 * for nothing. The state is kept as the server gave it; the settings keep
	 * their own draft until "Save".
	 */
	let status = $state<'loading' | 'ready' | 'error'>('loading');
	let backup = $state<BackupState | null>(null);
	let timer: ReturnType<typeof setTimeout> | undefined;
	// 1.15 (#168): the server's time zone, for the notice and for the next backup. Best effort: the page works without it.
	let settings = $state.raw<AdminSettings | null>(null);
	const notice = $derived(settings ? zoneNotice(settings, browserZone(), Date.now()) : null);
	// The automatic backup and the off-site copy are two forms under one "Save".
	const group = createPendingGroup();
	$effect(() => pending.register(group.source));

	async function expired() {
		session.expire();
		await goto(resolve('/login'));
	}

	function keep(state: BackupState) {
		backup = state;
		status = 'ready';
		schedule();
	}

	function schedule() {
		clearTimeout(timer);
		if (shouldPoll(backup)) timer = setTimeout(() => void poll(), POLL_MS);
	}

	/** Reads the state again; a failed read while a backup runs is tried again, not shown. */
	async function poll() {
		try {
			keep(await api.serverBackup.state());
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			else schedule();
		}
	}

	async function load() {
		status = 'loading';
		try {
			keep(await api.serverBackup.state());
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			else status = 'error';
		}
	}

	$effect(() => {
		void load();
		api.adminSettings().then(
			(read) => (settings = read),
			() => {}
		);
	});
	onDestroy(() => clearTimeout(timer));
</script>

<section class="flex max-w-3xl flex-col gap-8" aria-labelledby="backup-title">
	<div>
		<h2 id="backup-title" class="text-xl font-bold">{m.backup_title()}</h2>
		<p class="mt-1 text-muted-foreground">{m.backup_intro()}</p>
	</div>

	{#if status === 'loading'}
		<div class="flex flex-col gap-3" aria-busy="true">
			<Skeleton class="h-40 w-full" />
			<Skeleton class="h-64 w-full" />
		</div>
	{:else if status === 'error' || !backup}
		<div class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-3">
			<p role="alert" class="flex-1">{m.backup_load_error()}</p>
			<Button variant="secondary" size="sm" onclick={load}>{m.action_retry()}</Button>
		</div>
	{:else}
		{#if backup.running}
			<div class="rounded-lg border border-border-strong bg-card p-4" data-backup-running>
				<ProgressPanel
					progress={backup.running}
					title={`${m.backup_running_title()} · ${runningLabel(backup.running)}`}
				/>
			</div>
		{/if}
		<BackupNow
			estimate={backup.estimate}
			running={backup.running !== null}
			onstarted={() => void poll()}
		/>
		{#if notice}
			<ServerZoneNotice {notice} link />
		{/if}
		<SchedulePanel state={backup} onstate={keep} {settings} register={group.register} />
		<ArchiveList archives={backup.archives} />
		<OffsitePanel state={backup} onstate={keep} register={group.register} />
	{/if}
</section>

<SaveBar />
