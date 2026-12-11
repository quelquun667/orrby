<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import CircleCheckIcon from '@lucide/svelte/icons/circle-check';
	import CloudUploadIcon from '@lucide/svelte/icons/cloud-upload';
	import InfoIcon from '@lucide/svelte/icons/info';
	import { untrack } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { api } from '#lib/api/index.ts';
	import { ApiError } from '#lib/api/client.ts';
	import type { CheckFinding } from '#lib/api/types.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import CheckupList from '#lib/components/storage/CheckupList.svelte';
	import S3Fields, { type S3Key } from '#lib/components/storage/S3Fields.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Progress } from '#lib/components/ui/progress/index.ts';
	import Switch from '#lib/components/ui/switch/switch.svelte';
	import { pending, type PendingSource } from '#lib/forms/pending.svelte.ts';
	import { formatBytes, formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		copyWasStopped,
		offsiteChanges,
		offsiteDraftOf,
		offsiteErrorText,
		offsiteOf,
		offsiteProblemText,
		offsiteRequest,
		offsiteRunBlock,
		offsiteRunErrorText,
		offsiteSaveFailure,
		offsiteTriggerText,
		savedKeysFit,
		validateOffsite,
		type OffsiteField
	} from '#lib/serverbackup/offsite.ts';
	import { percentOf } from '#lib/serverbackup/rules.ts';
	import type { BackupState } from '#lib/serverbackup/types.ts';

	/*
	 * "Off-site copy" (1.5, #54): off by default. Like the automatic backup,
	 * nothing is sent as it is typed: every change goes through the "Save" bar
	 * of the shell. A setting that cannot work is never sent: the browser
	 * refuses the empty and malformed fields, and the server tries the bucket
	 * (write, read, delete) before it keeps a setting that is turned on, so
	 * the lines of that probe come back here when it fails. The keys are
	 * never shown: "saved" or not, and fields to replace them.
	 */
	let {
		state: backup,
		onstate,
		register = (source) => pending.register(source)
	}: {
		state: BackupState;
		/** The server's state after a save or a launch: the page keeps it. */
		onstate: (state: BackupState) => void;
		/** Where the pending changes are declared: the page's group, the save bar by default. */
		register?: (source: PendingSource) => () => void;
	} = $props();

	const locale = getLocale();
	const saved = $derived(offsiteOf(backup));
	let draft = $state(untrack(() => offsiteDraftOf(offsiteOf(backup))));
	let errors = $state<Partial<Record<OffsiteField, string>>>({});
	let findings = $state<CheckFinding[] | null>(null);
	let note = $state<string | null>(null);
	let starting = $state(false);
	let runNote = $state<string | null>(null);

	const count = $derived(offsiteChanges(draft, saved));
	const block = $derived(offsiteRunBlock(saved, count));
	const keysSaved = $derived(savedKeysFit(draft, saved));
	const running = $derived(saved.running);
	const last = $derived(saved.last);
	const blockText = $derived(
		block === 'needs_save'
			? m.offsite_run_needs_save()
			: block === 'needs_on'
				? m.offsite_run_needs_on()
				: block === 'running'
					? m.offsite_run_running()
					: null
	);

	/** The saved setting arrived again (a save, a reload): the form shows it. */
	function load() {
		draft = offsiteDraftOf(saved);
		errors = {};
		findings = null;
		note = null;
	}

	/** What typing in a field does: its own error goes away, and so does the probe's old answer. */
	function typed(key: S3Key | 'pathStyle' | 'keep') {
		if (key !== 'pathStyle') delete errors[key];
		findings = null;
	}

	async function save() {
		const found = validateOffsite(draft, saved);
		errors = Object.fromEntries(
			Object.entries(found).map(([field, problem]) => [
				field,
				offsiteProblemText(field as OffsiteField, problem)
			])
		);
		note = null;
		findings = null;
		if (Object.keys(found).length > 0) {
			pending.nudge();
			throw new Error('invalid');
		}
		try {
			onstate(await api.serverBackup.saveOffsite(offsiteRequest(draft, saved)));
			load();
			toast.success(m.offsite_saved());
		} catch (error) {
			if (error instanceof ApiError) {
				const failure = offsiteSaveFailure(error);
				if (failure) {
					errors = failure.fields;
					note = failure.note;
					findings = failure.findings;
				}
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
		runNote = null;
		try {
			onstate(await api.serverBackup.runOffsite());
			toast.success(m.offsite_run_started());
		} catch (error) {
			if (error instanceof ApiError) runNote = offsiteRunErrorText(error.code);
			else runNote = m.err_generic();
		} finally {
			starting = false;
		}
	}

	const progress = $derived(running ? percentOf(running.bytes_done, running.bytes_total) : 0);
	const retryAt = $derived(saved.next_retry_at ? new Date(saved.next_retry_at) : null);
</script>

<section class="flex flex-col gap-4" aria-labelledby="offsite-title" data-backup-offsite>
	<div>
		<h3 id="offsite-title" class="text-lg font-semibold">{m.offsite_title()}</h3>
		<p class="text-muted-foreground">{m.offsite_text()}</p>
	</div>

	{#if saved.paused_after_restore}
		<p
			class="flex max-w-xl items-start gap-2 rounded-md bg-warning-soft p-3 text-sm"
			data-offsite-paused
		>
			<CircleAlertIcon class="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
			<span>{m.offsite_paused_after_restore()}</span>
		</p>
	{/if}

	<form
		class="flex max-w-xl flex-col gap-4"
		novalidate
		onsubmit={(event) => event.preventDefault()}
	>
		<div class="flex items-center gap-3">
			<Switch bind:checked={draft.enabled} aria-labelledby="offsite-switch" />
			<span id="offsite-switch" class="font-semibold">{m.offsite_switch()}</span>
		</div>

		{#if draft.enabled}
			<div class="grid gap-4 sm:grid-cols-2" data-offsite-fields>
				<S3Fields
					bind:values={draft}
					idPrefix="offsite"
					errorFor={(key) => errors[key] ?? null}
					oninput={typed}
					prefixLabel={m.offsite_prefix_label()}
					prefixHint={m.offsite_prefix_hint()}
					prefixPlaceholder="orrby-backups/"
					{keysSaved}
				/>
				<Field
					id="offsite-keep"
					label={m.offsite_keep()}
					hint={m.offsite_keep_hint()}
					bind:value={draft.keep}
					error={errors.keep ?? null}
					inputmode="numeric"
					autocomplete="off"
					class="max-w-48"
					oninput={() => typed('keep')}
				/>
			</div>
			{#if saved.same_bucket_as_storage}
				<p
					class="flex items-start gap-2 rounded-md bg-warning-soft p-3 text-sm"
					data-offsite-same-bucket
				>
					<CircleAlertIcon
						class="mt-0.5 size-4 shrink-0 text-warning"
						aria-hidden="true"
					/>
					<span>{m.offsite_same_bucket()}</span>
				</p>
			{/if}
			<p class="flex items-start gap-2 rounded-md bg-primary-soft p-3 text-sm">
				<InfoIcon class="mt-0.5 size-4 shrink-0 text-primary-ink" aria-hidden="true" />
				<span>{m.offsite_lost_warning()}</span>
			</p>
			{#if backup.schedule.no_passphrase}
				<p
					class="flex items-start gap-2 rounded-md bg-warning-soft p-3 text-sm"
					data-offsite-unprotected
				>
					<CircleAlertIcon
						class="mt-0.5 size-4 shrink-0 text-warning"
						aria-hidden="true"
					/>
					<span>{m.backup_no_passphrase_offsite()}</span>
				</p>
			{/if}
		{/if}

		{#if findings}
			<div data-offsite-probe>
				<h4 class="mb-2 font-semibold">{m.setup_s3_test_title()}</h4>
				<CheckupList {findings} sort={false} label={m.setup_s3_test_title()} />
			</div>
		{/if}
		{#if note}
			<p role="alert" class="text-sm text-destructive" data-offsite-note>{note}</p>
		{/if}
	</form>

	{#if running}
		<div
			class="flex max-w-xl flex-col gap-2 rounded-lg border border-border-strong bg-card p-3"
			data-offsite-running
		>
			<p class="font-semibold">{m.offsite_running_title()}</p>
			<div role="status" class="text-sm text-muted-foreground">
				{running.name
					? m.offsite_running_sending({ name: running.name })
					: m.offsite_running_listing()}
			</div>
			<Progress
				value={progress}
				aria-label={m.offsite_running_title()}
				aria-valuetext={`${progress} %`}
				class="max-w-xl"
			/>
			<p class="text-sm text-muted-foreground tabular-nums">
				{#if running.bytes_total > 0}
					{m.backup_progress_bytes({
						done: formatBytes(running.bytes_done, locale),
						total: formatBytes(running.bytes_total, locale)
					})}
					·
				{/if}
				{m.offsite_running_counts({ sent: running.sent, removed: running.removed })}
			</p>
		</div>
	{/if}

	<div class="flex flex-wrap items-center gap-3">
		<Button
			type="button"
			variant="secondary"
			disabled={blockText !== null}
			loading={starting}
			aria-describedby={blockText ? 'offsite-run-hint' : undefined}
			onclick={runNow}
			data-offsite-run
		>
			<CloudUploadIcon aria-hidden="true" />
			{starting ? m.offsite_run_busy() : m.offsite_run()}
		</Button>
		{#if blockText}
			<p id="offsite-run-hint" class="text-sm text-muted-foreground">{blockText}</p>
		{/if}
	</div>
	{#if runNote}
		<p role="alert" class="text-sm text-destructive" data-offsite-run-note>{runNote}</p>
	{/if}

	<div class="max-w-xl rounded-lg border border-border p-3 text-sm" data-offsite-last>
		<p class="font-semibold">{m.offsite_last_title()}</p>
		{#if last === null}
			<p class="mt-1 text-muted-foreground">{m.offsite_last_none()}</p>
		{:else}
			<p class="mt-1 flex flex-wrap items-center gap-x-2">
				{#if last.ok}
					<CircleCheckIcon class="size-4 text-success" aria-hidden="true" />
					<span class="font-semibold" data-offsite-last-state="ok">
						{m.offsite_last_ok()}
					</span>
				{:else if copyWasStopped(last)}
					<InfoIcon class="size-4 text-muted-foreground" aria-hidden="true" />
					<span class="font-semibold" data-offsite-last-state="stopped">
						{m.offsite_last_stopped()}
					</span>
				{:else}
					<CircleAlertIcon class="size-4 text-destructive" aria-hidden="true" />
					<span class="font-semibold text-destructive" data-offsite-last-state="failed">
						{m.offsite_last_failed()}
					</span>
				{/if}
				<span class="text-muted-foreground">
					{formatExactDate(new Date(last.at), locale)}
				</span>
			</p>
			<p class="mt-1 text-muted-foreground tabular-nums">
				{m.offsite_last_summary({
					trigger: offsiteTriggerText(last.trigger),
					seconds: Math.max(1, Math.round(last.duration_ms / 1000))
				})}
				{m.offsite_last_sent({ count: last.sent.length })}
				·
				{m.offsite_last_removed({ count: last.removed.length })}
			</p>
			{#if !last.ok && copyWasStopped(last)}
				<p class="mt-1">{offsiteErrorText('offsite_stopped')}</p>
			{:else if !last.ok && last.error}
				<p class="mt-1" data-offsite-last-error={last.error.code}>
					{offsiteErrorText(last.error.code)}
				</p>
			{/if}
			{#if last.warnings.length > 0}
				<div class="mt-2 rounded-md bg-warning-soft p-2" data-offsite-warnings>
					<p class="font-semibold">
						{m.offsite_warning_title({ count: last.warnings.length })}
					</p>
					<ul class="mt-1 list-disc ps-5 font-mono text-sm [overflow-wrap:anywhere]">
						{#each last.warnings as warning (warning.name)}
							<li>{warning.name}</li>
						{/each}
					</ul>
					<p class="mt-1">{m.offsite_warning_text()}</p>
				</div>
			{/if}
		{/if}
		{#if retryAt && saved.enabled}
			<p class="mt-1 text-muted-foreground" data-offsite-retry>
				{m.offsite_next_retry({ date: formatExactDate(retryAt, locale) })}
			</p>
		{/if}
	</div>

	{#if saved.enabled || saved.bucket}
		<section class="flex max-w-3xl flex-col gap-2" aria-labelledby="offsite-bucket-title">
			<h4 id="offsite-bucket-title" class="font-semibold">{m.offsite_bucket_title()}</h4>
			{#if saved.bucket === null}
				<p class="text-sm text-muted-foreground" data-offsite-bucket-none>
					{m.offsite_bucket_none()}
				</p>
			{:else}
				<p class="text-sm text-muted-foreground">
					{m.offsite_bucket_seen({
						date: formatExactDate(new Date(saved.bucket.seen_at), locale)
					})}
				</p>
				{#if saved.bucket.archives.length === 0}
					<p class="text-sm" data-offsite-bucket-empty>{m.offsite_bucket_empty()}</p>
				{:else}
					<ul
						class="divide-y divide-border overflow-hidden rounded-lg border border-border bg-card"
						aria-label={m.offsite_bucket_label()}
						data-offsite-bucket
					>
						{#each saved.bucket.archives as archive (archive.name)}
							<li class="px-4 py-2">
								<p class="font-mono text-sm [overflow-wrap:anywhere]">
									{archive.name}
								</p>
								<p class="text-sm text-muted-foreground tabular-nums">
									{formatExactDate(new Date(archive.created_at), locale)} ·
									{formatBytes(archive.size, locale)}
								</p>
							</li>
						{/each}
					</ul>
				{/if}
			{/if}
		</section>
	{/if}
</section>
