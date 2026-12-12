<script lang="ts">
	import DownloadIcon from '@lucide/svelte/icons/download';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import { untrack } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { explorer } from '#lib/files/explorer.svelte.ts';
	import type { FileEntry } from '#lib/files/model.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import {
		action_download,
		action_restore,
		action_undo,
		history_toast_undone,
		history_toast_version_restored,
		history_version_by,
		history_version_current,
		history_version_download_named,
		history_version_restore_named,
		history_version_unavailable,
		history_versions_error,
		history_versions_loading,
		history_versions_title
	} from '#lib/paraglide/messages.js';
	import type { Api, FileVersion } from './contract.ts';
	import { historyErrorMessage } from './errors.ts';
	import { badgeDate, sharedMinutes } from './timeline.ts';
	import { undoRestore } from './restore.ts';
	import { restoreVersionOf } from './versions.ts';

	/*
	 * The "Versions" section of a file's details: each content the file had,
	 * with its date, size and author, and what can be done with it. Restoring a
	 * version makes it the content again (the one it replaces stays in the list);
	 * the Undo of the toast restores the one that was current.
	 */
	let {
		entry,
		canRestore,
		api = explorer.api
	}: {
		entry: FileEntry;
		canRestore: boolean;
		api?: Pick<
			Api,
			'historyVersions' | 'restoreVersion' | 'restoreToDate' | 'historyVersionUrl'
		>;
	} = $props();
	let versions = $state.raw<FileVersion[] | null>(null);
	let failed = $state(false);
	let busy = $state<string | null>(null);

	// The file can go while its versions load (the selection changed): `entry` is null by then.
	const currentId = () => (entry as FileEntry | null)?.id;

	async function load(id: string) {
		try {
			const answer = await api.historyVersions(id);
			if (id === currentId()) versions = answer.versions;
		} catch {
			if (id === currentId()) failed = true;
		}
	}
	$effect(() => {
		const id = currentId();
		versions = null;
		failed = false;
		if (id !== undefined) untrack(() => void load(id));
	});

	const nowS = Math.floor(Date.now() / 1000);
	const meta = (v: FileVersion) =>
		[formatBytes(v.size, getLocale()), v.by ? history_version_by({ name: v.by.name }) : null]
			.filter(Boolean)
			.join(' · ');
	const sharing = $derived(sharedMinutes((versions ?? []).map((v) => v.at)));
	const date = (at: number) => badgeDate(at, getLocale(), nowS, sharing.has(at));

	async function restore(version: FileVersion) {
		busy = version.id;
		try {
			const result = await restoreVersionOf(api, entry.id, version);
			versions = result.versions;
			void explorer.reload();
			toast(history_toast_version_restored({ date: date(version.at) }), {
				duration: 12_000,
				...(result.undoAt !== null
					? {
							action: {
								label: action_undo(),
								onClick: () => void undo(result.undoAt!)
							}
						}
					: {})
			});
		} catch (error) {
			toast.error(historyErrorMessage(error));
			void load(entry.id);
		} finally {
			busy = null;
		}
	}

	async function undo(undoAt: number) {
		try {
			await undoRestore(api, { nodeId: entry.id }, undoAt);
			void explorer.reload();
			void load(entry.id);
			toast(history_toast_undone());
		} catch (error) {
			toast.error(historyErrorMessage(error));
		}
	}
</script>

<section
	aria-labelledby="versions-title-{entry.id}"
	data-testid="versions"
	class="flex flex-col gap-2 border-t pt-3.5"
>
	<h3 id="versions-title-{entry.id}" class="text-sm font-semibold">{history_versions_title()}</h3>
	{#if failed}
		<p role="alert" class="text-sm text-destructive">{history_versions_error()}</p>
	{:else if versions === null}
		<div role="status" aria-busy="true">
			<span class="sr-only">{history_versions_loading()}</span>
			<Skeleton class="h-10 w-full" />
		</div>
	{:else}
		<ul class="flex max-h-52 flex-col gap-1 overflow-y-auto" data-testid="versions-list">
			{#each versions as version (version.id)}
				<li
					data-testid="version"
					class="flex items-center gap-2 rounded-md border px-2.5 py-2 {version.available
						? ''
						: 'opacity-60'}"
				>
					<div class="flex min-w-0 flex-1 flex-col">
						<span class="truncate text-sm font-medium">
							{date(version.at)}{#if version.current}
								<span class="ms-1 text-xs font-normal text-primary-ink">
									{history_version_current()}
								</span>{/if}
						</span>
						<span class="truncate text-xs text-muted-foreground">
							{meta(version)}
						</span>
					</div>
					{#if !version.available}
						<span class="text-xs text-muted-foreground">
							{history_version_unavailable()}
						</span>
					{:else if !version.current}
						{#if canRestore}
							<Button
								variant="ghost"
								size="icon"
								aria-label={history_version_restore_named({
									date: date(version.at)
								})}
								title={action_restore()}
								disabled={busy !== null}
								onclick={() => void restore(version)}
							>
								<RotateCcwIcon aria-hidden="true" />
							</Button>
						{/if}
						<Button
							variant="ghost"
							size="icon"
							aria-label={history_version_download_named({ date: date(version.at) })}
							title={action_download()}
							href={api.historyVersionUrl(entry.id, version.id, true)}
							download
						>
							<DownloadIcon aria-hidden="true" />
						</Button>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>
