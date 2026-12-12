<script lang="ts">
	import DownloadIcon from '@lucide/svelte/icons/download';
	import { api } from '#lib/api/index.ts';
	import { ApiError } from '#lib/api/client.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { formatBytes, formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import type { BackupArchive } from '#lib/serverbackup/types.ts';

	/*
	 * The files of the backup folder, newest first, each with a "Download"
	 * button. The download asks the recent confirmation first (a call whose
	 * answer can be read), then the browser fetches the file by a plain link:
	 * it is saved as it arrives, never held in memory.
	 */
	let { archives }: { archives: BackupArchive[] } = $props();

	const anyOpen = $derived(archives.some((archive) => archive.protection === 'none'));

	const locale = getLocale();
	let busy = $state<string | null>(null);
	let failed = $state(false);

	async function download(name: string) {
		busy = name;
		failed = false;
		try {
			await api.serverBackup.confirmArchive(name);
			const link = document.createElement('a');
			link.href = api.serverBackup.archiveUrl(name);
			link.download = name;
			document.body.append(link);
			link.click();
			link.remove();
		} catch (error) {
			if (!(error instanceof ApiError && error.code === 'cancelled')) failed = true;
		} finally {
			busy = null;
		}
	}
</script>

<section class="flex flex-col gap-3" aria-labelledby="backup-archives-title" data-backup-archives>
	<h3 id="backup-archives-title" class="text-lg font-semibold">{m.backup_archives_title()}</h3>
	{#if archives.length === 0}
		<p class="text-muted-foreground" data-backup-archives-empty>{m.backup_archives_empty()}</p>
	{:else}
		<ul
			class="max-w-3xl divide-y divide-border overflow-hidden rounded-lg border border-border bg-card"
			aria-label={m.backup_archives_label()}
		>
			{#each archives as archive (archive.name)}
				<li class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 px-4 py-3">
					<div class="min-w-0">
						<p
							class="font-mono text-sm [overflow-wrap:anywhere]"
							data-backup-archive-name
						>
							{archive.name}
						</p>
						<p class="text-sm text-muted-foreground tabular-nums">
							{formatExactDate(new Date(archive.created_at), locale)} ·
							{formatBytes(archive.size, locale)}
						</p>
						{#if archive.protection === 'none'}
							<p
								class="mt-1 inline-block rounded-full bg-warning-soft px-2 py-0.5 text-sm font-semibold text-warning"
								data-backup-archive-protection="none"
							>
								{m.backup_no_passphrase_label()}
							</p>
						{:else if archive.protection === 'unknown'}
							<p
								class="mt-1 inline-block rounded-full bg-secondary px-2 py-0.5 text-sm font-semibold text-muted-foreground"
								data-backup-archive-protection="unknown"
							>
								{m.backup_no_passphrase_unreadable()}
							</p>
						{/if}
					</div>
					<Button
						type="button"
						variant="secondary"
						size="sm"
						loading={busy === archive.name}
						disabled={busy !== null}
						aria-label={m.backup_archives_download_label({ name: archive.name })}
						onclick={() => download(archive.name)}
						data-backup-archive-download
					>
						<DownloadIcon aria-hidden="true" />
						{m.backup_archives_download()}
					</Button>
				</li>
			{/each}
		</ul>
	{/if}
	{#if anyOpen}
		<p class="max-w-3xl text-sm text-muted-foreground" data-backup-archives-open-note>
			{m.backup_no_passphrase_archives_note()}
		</p>
	{/if}
	<div role="status">
		{#if failed}
			<p class="text-sm text-destructive" data-backup-archives-failed>
				{m.backup_archives_failed()}
			</p>
		{/if}
	</div>
</section>
