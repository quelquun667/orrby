<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import CircleCheckIcon from '@lucide/svelte/icons/circle-check';
	import FileUpIcon from '@lucide/svelte/icons/file-up';
	import MinusIcon from '@lucide/svelte/icons/minus';
	import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
	import { onDestroy, onMount, tick } from 'svelte';
	import { api, ApiError, MOCK_API } from '#lib/api/index.ts';
	import { RESET_COMMAND, RESET_COMMAND_DOCKER } from '#lib/admin/address.ts';
	import CommandBlock from '#lib/components/app/CommandBlock.svelte';
	import Field from '#lib/components/auth/Field.svelte';
	import ProgressPanel from '#lib/components/backup/ProgressPanel.svelte';
	import RestoreConfirmDialog from '#lib/components/setup/RestoreConfirmDialog.svelte';
	import RestoreFromBucket from '#lib/components/setup/RestoreFromBucket.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Progress } from '#lib/components/ui/progress/index.ts';
	import { formatBytes, formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		addressChoice,
		bucketView,
		JOB_POLL_MS,
		restoreBaseUrl,
		resumable,
		skipsPassphrase,
		sourceOf,
		startRestoreUpload,
		waitForServer,
		type RestoreUploadHandle
	} from '#lib/serverbackup/restore.ts';
	import { percentOf, restoreErrorText } from '#lib/serverbackup/rules.ts';
	import type {
		RestoreJob,
		RestoreManifestResponse,
		RestoreState
	} from '#lib/serverbackup/types.ts';

	/*
	 * The restore at setup, in the wizard's own style: the source (a file of
	 * the server's folder, one sent from this device by tus, resumable, or one
	 * the server downloads from an S3 bucket: RestoreFromBucket),
	 * the passphrase, the summary of what the archive holds, then the restore
	 * with its progress. When the job is done the server restarts by itself:
	 * the screen says the restore is done, waits for `/healthz`, then for the
	 * setup status to say "done", and leads to the sign-in on a click only
	 * (the end screen is never skipped). A failed job says why in words and
	 * offers to try again or to go back to the choice. Nothing is kept of the
	 * passphrase after it is sent.
	 *
	 * 1.8 (#94): the archive is first read with an empty passphrase. One made
	 * without a passphrase opens: the passphrase step is skipped and the
	 * summary says so. Any other answers `backup_passphrase_needed` and the
	 * step is asked as before. When the backup keeps an address that is not
	 * the page's, the summary asks which to keep (the backup's by default);
	 * the choice goes with the restore request, `baseUrl`.
	 */
	let {
		run,
		onback,
		onready,
		prefill
	}: {
		/**
		 * A call with the setup code: a refused code or a finished setup is
		 * handled by the wizard, except a finished setup with `expectDone`,
		 * which is the restore's own restart and is left to this screen.
		 */
		run: <T>(
			call: (code: string) => Promise<T>,
			options?: { expectDone?: boolean }
		) => Promise<T>;
		/** Back to the choice "new server / restore". */
		onback: () => void;
		/** The person asks for the sign-in, from the end screen. */
		onready: () => void;
		/** `dev:mock` only: opens a stage with a source and a passphrase already given. */
		prefill?: 'passphrase' | 'summary' | null;
	} = $props();

	type Stage = 'source' | 'passphrase' | 'summary' | 'running' | 'done' | 'failed';
	const STAGES: Stage[] = ['source', 'passphrase', 'summary', 'running'];
	const LABELS = [
		m.restore_step_source,
		m.restore_step_passphrase,
		m.restore_step_summary,
		m.restore_step_run
	];
	const locale = getLocale();

	let stage = $state<Stage>('source');
	let loading = $state(true);
	let info = $state<RestoreState | null>(null);
	let loadError = $state(false);
	let refreshing = $state(false);
	let pick = $state<
		{ kind: 'folder'; name: string } | { kind: 'upload'; id: string; name: string } | null
	>(null);
	let passphrase = $state('');
	let problem = $state<string | null>(null);
	let busy = $state(false);
	let summary = $state<RestoreManifestResponse | null>(null);
	let job = $state<RestoreJob | null>(null);
	let confirmOpen = $state(false);
	/** The archive opened without a passphrase: the step was skipped, Back leads to the choice. */
	let openArchive = $state(false);
	/** Which address the restore keeps, when it asks (1.8, Q3). */
	let addressPick = $state<'keep' | 'page'>('keep');
	let waiting = $state<'waiting' | 'ready' | 'timeout'>('waiting');
	let container = $state<HTMLElement>();
	let alive = true;

	/* The upload from this device. */
	let uploading = $state<{ name: string; received: number; total: number } | null>(null);
	let uploadProblem = $state<string | null>(null);
	let handle: RestoreUploadHandle | null = null;
	let cancelling = $state(false);

	const stageIndex = $derived(
		STAGES.indexOf(stage === 'done' || stage === 'failed' ? 'running' : stage)
	);
	/** A download from a bucket running on the server: the restore waits for it. */
	const bucket = $derived(bucketView(info));
	const bucketRunning = $derived(bucket.kind === 'running');
	const pickedName = $derived(pick?.kind === 'folder' ? pick.name : (pick?.name ?? ''));
	/** The question of the address: the backup keeps one that is not the page's. */
	const address = $derived(
		summary && summary.base_url_from_env !== true
			? addressChoice(summary.manifest.base_url, location.origin)
			: null
	);
	/** `ORRBY_BASE_URL` is set on the server: it wins, so nothing is asked. */
	const addressFromEnv = $derived(summary?.base_url_from_env === true);

	/** The passphrase step of an archive without one is never shown: it is "not needed", not done. */
	const skipped = (index: number) =>
		openArchive && STAGES[index] === 'passphrase' && index < stageIndex;

	/** Focus goes to the first control of the stage, or to its title. */
	async function focusStage() {
		await tick();
		(
			container?.querySelector<HTMLElement>('[data-autofocus]') ??
			container?.querySelector<HTMLElement>('#restore-title')
		)?.focus({ preventScroll: true });
	}

	function go(next: Stage) {
		stage = next;
		problem = null;
		void focusStage();
	}

	async function load() {
		refreshing = true;
		loadError = false;
		try {
			info = await run((code) => api.serverBackup.restoreState(code));
			// A restore under way (a reload of the page, a second browser) is followed, not started again.
			if (info.job) {
				job = info.job;
				if (info.job.state === 'running') go('running');
				else if (info.job.state === 'failed') go('failed');
				else await finished();
			}
		} catch {
			loadError = true;
		} finally {
			loading = false;
			refreshing = false;
		}
	}

	async function applyPrefill() {
		if (!MOCK_API || !prefill || !info || info.job) return;
		const first = info.folder.archives[0];
		if (!first) return;
		pick = { kind: 'folder', name: first.name };
		passphrase = 'correct horse battery';
		if (prefill === 'passphrase') {
			go('passphrase');
			return;
		}
		await continueFromSource();
		if (stage === 'passphrase') await readSummary();
	}

	onMount(() => {
		void load().then(applyPrefill);
	});

	/* ---- The source ---- */

	async function chooseFile(event: Event) {
		const input = event.currentTarget as HTMLInputElement;
		const file = input.files?.[0];
		input.value = '';
		if (!file) return;
		uploadProblem = null;
		pick = null;
		uploading = { name: file.name, received: 0, total: file.size };
		handle = startRestoreUpload(
			file,
			{
				endpoint: api.serverBackup.restoreUploadEndpoint(),
				// Read before each request: after a restart, the new code typed is the one sent.
				code: () => run((code) => Promise.resolve(code)),
				// The same file (name and size) continues an upload the server holds (GET /setup/restore).
				serverUpload: info?.upload ?? null
			},
			{
				onProgress: (received, total) => {
					if (uploading) uploading = { name: file.name, received, total };
				},
				onDone: (id) => {
					uploading = null;
					handle = null;
					pick = { kind: 'upload', id, name: file.name };
				},
				onError: (failure) => {
					uploading = null;
					handle = null;
					uploadProblem =
						failure.code === 'backup_no_space'
							? m.restore_err_no_space()
							: failure.code === 'setup_code_invalid' ||
								  failure.code === 'setup_code_expired' ||
								  failure.code === 'setup_done' ||
								  failure.code === 'upload_busy'
								? restoreErrorText(failure.code)
								: m.restore_source_upload_failed();
					void load();
				}
			}
		);
		handle.start();
	}

	/**
	 * Gives up the upload: the server deletes it (tus termination). A refusal
	 * is said, and the panel stays so the person can try again; the upload
	 * is stopped either way.
	 */
	async function cancelUpload() {
		if (!handle || cancelling) return;
		cancelling = true;
		uploadProblem = null;
		const failure = await handle.cancel();
		cancelling = false;
		if (failure) {
			uploadProblem = m.restore_source_upload_cancel_failed({
				reason:
					failure.status === 0 ? m.err_network() : restoreErrorText(failure.code ?? '')
			});
			return;
		}
		handle = null;
		uploading = null;
		void load();
	}

	/* ---- The summary ---- */

	/**
	 * Reads the archive's summary with the passphrase; the refusals of the
	 * contract are said in words. Returns `needed` when the archive has a
	 * passphrase and none was given (the first look, with an empty one).
	 */
	async function loadSummary(given: string): Promise<'ok' | 'needed' | 'failed'> {
		if (!pick) return 'failed';
		busy = true;
		problem = null;
		try {
			const request = { source: sourceOf(pick), passphrase: given };
			const answer = await run((code) => api.serverBackup.restoreManifest(code, request));
			// Only the server's word `none` skips the step: the answer of an older server (no field) asks it.
			if (given === '' && !skipsPassphrase(answer)) return 'needed';
			summary = answer;
			openArchive = skipsPassphrase(answer);
			addressPick = 'keep';
			go('summary');
			return 'ok';
		} catch (error) {
			if (error instanceof ApiError) {
				if (error.code === 'backup_passphrase_needed') return 'needed';
				// A code already handled by the wizard (a lost code) leaves the screen as it is.
				if (
					error.code !== 'setup_code_invalid' &&
					error.code !== 'setup_code_expired' &&
					error.code !== 'setup_done'
				) {
					problem = restoreErrorText(error.code);
					if (error.code === 'backup_not_found') void load();
				}
			} else problem = m.restore_err_generic();
			return 'failed';
		} finally {
			busy = false;
		}
	}

	/** The source is chosen: look at the archive without a passphrase first, and ask for one only if it has one. */
	async function continueFromSource() {
		openArchive = false;
		passphrase = '';
		const result = await loadSummary('');
		if (result === 'needed') go('passphrase');
	}

	/** The passphrase step: read the archive with what was typed. */
	async function readSummary() {
		if (!pick) return;
		if (passphrase === '') {
			problem = m.restore_passphrase_empty();
			return;
		}
		await loadSummary(passphrase);
	}

	/**
	 * 1.10: the archive's S3 bucket does not answer (`restore_storage_unreachable`):
	 * the person may restore the files to this machine's disk instead; the next
	 * restore then carries `storageFallback: 'local'`.
	 */
	let fallback = $state(false);
	let problemCode = $state('');

	async function start() {
		if (!pick) return;
		busy = true;
		problem = null;
		problemCode = '';
		try {
			const request = {
				source: sourceOf(pick),
				passphrase,
				...restoreBaseUrl(address, addressPick),
				...(fallback && summary?.manifest.storage.kind === 's3'
					? { storageFallback: 'local' as const }
					: {})
			};
			await run((code) => api.serverBackup.restoreStart(code, request));
			// The passphrase has done its work: it is not kept.
			passphrase = '';
			confirmOpen = false;
			job = null;
			go('running');
		} catch (error) {
			confirmOpen = false;
			if (error instanceof ApiError) {
				if (error.code === 'restore_running') {
					// Already running (another tab): follow it.
					go('running');
				} else if (
					error.code !== 'setup_code_invalid' &&
					error.code !== 'setup_code_expired' &&
					error.code !== 'setup_done'
				) {
					problem = restoreErrorText(error.code);
					problemCode = error.code;
				}
			} else problem = m.restore_err_generic();
		} finally {
			busy = false;
		}
	}

	/** True when the failure is the archive's bucket and the archive says its files were on S3. */
	const canFallBack = $derived(
		summary?.manifest.storage.kind === 's3' &&
			(problemCode === 'restore_storage_unreachable' ||
				job?.error?.code === 'restore_storage_unreachable')
	);

	/* ---- The job ---- */

	let timer: ReturnType<typeof setTimeout> | undefined;

	async function poll() {
		try {
			// The restart that ends the restore makes the setup "done" (409 setup_done):
			// that is this screen's own end, not a setup finished elsewhere.
			const state = await run((code) => api.serverBackup.restoreState(code), {
				expectDone: true
			});
			info = state;
			job = state.job;
			if (state.job?.state === 'failed') {
				go('failed');
				return;
			}
			if (state.job?.state === 'done') {
				await finished();
				return;
			}
		} catch (error) {
			// The restart ended the setup: the server answers "done" now.
			if (error instanceof ApiError && error.code === 'setup_done') {
				await finished();
				return;
			}
			// Anything else (the server restarting, a bad moment): ask again.
		}
		if (alive && stage === 'running') timer = setTimeout(() => void poll(), JOB_POLL_MS);
	}

	$effect(() => {
		if (stage !== 'running') return;
		timer = setTimeout(() => void poll(), JOB_POLL_MS);
		return () => clearTimeout(timer);
	});

	/**
	 * The job is done: the server restarts. The end screen waits for it, then
	 * offers the sign-in; it never leaves by itself.
	 */
	async function finished() {
		go('done');
		waiting = 'waiting';
		const result = await waitForServer({
			healthz: async () => {
				if (MOCK_API) return true;
				const response = await fetch('/healthz', { cache: 'no-store' });
				return response.ok;
			},
			setupDone: async () => (await api.setupStatus()).done,
			sleep: (ms) => new Promise((resolve) => setTimeout(resolve, ms)),
			now: () => Date.now(),
			cancelled: () => !alive
		});
		if (result === 'cancelled') return;
		waiting = result === 'ready' ? 'ready' : 'timeout';
		// The status line says the button is there (role="status"); focus goes to it too, unless
		// the person moved it elsewhere on the page meanwhile.
		await tick();
		const active = document.activeElement;
		if (!active || active === document.body || container?.contains(active)) {
			container?.querySelector<HTMLElement>('[data-restore-open]')?.focus();
		}
	}

	onDestroy(() => {
		alive = false;
		clearTimeout(timer);
		// Leaving (a code lost to a restart, Back) keeps the upload: the same file continues it.
		void handle?.stop();
	});

	/** The lines of the summary: what the archive holds, as the server's manifest says. */
	const rows = $derived.by((): [string, string][] => {
		if (!summary) return [];
		const manifest = summary.manifest;
		const storage = manifest.storage;
		return [
			[m.restore_summary_date(), formatExactDate(new Date(manifest.created_at), locale)],
			[m.restore_summary_version(), manifest.orrby_version],
			[m.restore_summary_accounts(), String(manifest.accounts)],
			[m.restore_summary_spaces(), String(manifest.spaces)],
			[m.restore_summary_objects(), String(manifest.objects)],
			[
				m.restore_summary_size(),
				formatBytes(manifest.object_bytes + manifest.database_bytes, locale)
			],
			[
				m.restore_summary_storage(),
				storage.kind === 's3'
					? m.restore_summary_storage_s3({ bucket: storage.bucket ?? '' })
					: m.restore_summary_storage_local()
			]
		];
	});
</script>

<div bind:this={container}>
	{#if stage !== 'done' && stage !== 'failed'}
		<ol class="mb-6 flex items-center gap-2" aria-label={m.restore_steps_label()}>
			{#each LABELS as label, index (index)}
				<li
					class="flex items-center gap-2 not-last:flex-1 not-last:after:h-px not-last:after:min-w-3 not-last:after:flex-1 not-last:after:bg-border-strong"
					aria-current={index === stageIndex ? 'step' : undefined}
				>
					<span
						class={[
							'grid size-7 shrink-0 place-items-center rounded-full text-sm font-bold',
							index < stageIndex &&
								!skipped(index) &&
								'bg-primary text-primary-foreground',
							index < stageIndex &&
								skipped(index) &&
								'bg-secondary text-muted-foreground ring-1 ring-border-strong',
							index === stageIndex &&
								'bg-primary-soft text-primary-ink ring-2 ring-primary',
							index > stageIndex &&
								'bg-secondary text-muted-foreground ring-1 ring-border-strong'
						]}
					>
						{#if index < stageIndex && skipped(index)}
							<MinusIcon class="size-4" aria-hidden="true" />
						{:else if index < stageIndex}
							<CheckIcon class="size-4" aria-hidden="true" />
						{:else}
							{index + 1}
						{/if}
					</span>
					<span
						class={[
							'text-base whitespace-nowrap',
							index === stageIndex
								? 'hidden font-semibold sm:inline'
								: 'hidden text-muted-foreground md:inline'
						]}
					>
						{label()}
					</span>
					{#if skipped(index)}
						<span
							class="text-sm whitespace-nowrap text-muted-foreground not-md:sr-only"
							data-step-skipped
						>
							{m.restore_step_not_needed()}
						</span>
					{/if}
				</li>
			{/each}
		</ol>
	{/if}

	{#if stage === 'source'}
		<h2 id="restore-title" tabindex="-1" class="text-xl font-bold outline-none">
			{m.restore_source_title()}
		</h2>
		{#if loading}
			<p class="mt-4 text-muted-foreground" aria-busy="true">…</p>
		{:else if loadError || !info}
			<div class="mt-4 flex flex-wrap items-center gap-3">
				<p role="alert" class="flex-1">{m.restore_err_generic()}</p>
				<Button type="button" variant="secondary" size="sm" onclick={load}>
					{m.action_retry()}
				</Button>
			</div>
		{:else}
			<section class="mt-5" aria-labelledby="restore-folder-title">
				<div class="flex flex-wrap items-center justify-between gap-2">
					<h3 id="restore-folder-title" class="font-semibold">
						{m.restore_source_folder()}
					</h3>
					<Button
						type="button"
						variant="ghost"
						size="sm"
						loading={refreshing}
						onclick={load}
						data-restore-refresh
					>
						<RefreshCwIcon aria-hidden="true" />
						{m.restore_source_refresh()}
					</Button>
				</div>
				{#if info.folder.archives.length === 0}
					<p class="mt-2 text-sm text-muted-foreground" data-restore-folder-empty>
						{m.restore_source_folder_empty({ folder: info.folder.path })}
					</p>
				{:else}
					<fieldset class="mt-2 flex flex-col gap-2">
						<legend class="sr-only">{m.restore_source_folder()}</legend>
						{#each info.folder.archives as archive, index (archive.name)}
							<label
								class="flex cursor-pointer items-start gap-3 rounded-lg border border-border-strong p-3 has-checked:border-primary has-checked:bg-primary-soft"
							>
								<input
									type="radio"
									name="restore-source"
									class="mt-1 size-4 accent-primary"
									checked={pick?.kind === 'folder' && pick.name === archive.name}
									data-autofocus={index === 0 ? '' : undefined}
									onchange={() => (pick = { kind: 'folder', name: archive.name })}
								/>
								<span class="min-w-0">
									<span class="block font-mono text-sm [overflow-wrap:anywhere]">
										{archive.name}
									</span>
									<span class="block text-sm text-muted-foreground tabular-nums">
										{formatExactDate(new Date(archive.created_at), locale)} ·
										{formatBytes(archive.size, locale)}
									</span>
								</span>
							</label>
						{/each}
					</fieldset>
				{/if}
			</section>

			<section class="mt-6" aria-labelledby="restore-upload-title">
				<h3 id="restore-upload-title" class="font-semibold">{m.restore_source_upload()}</h3>
				{#if uploading}
					<div class="mt-2 flex flex-col gap-2" data-restore-uploading>
						<p class="text-sm">
							{m.restore_source_uploading({ name: uploading.name })}
						</p>
						<Progress
							value={percentOf(uploading.received, uploading.total)}
							aria-label={m.restore_source_uploading({ name: uploading.name })}
							class="max-w-xl"
						/>
						<p class="text-sm text-muted-foreground tabular-nums" role="status">
							{m.restore_source_upload_percent({
								percent: percentOf(uploading.received, uploading.total)
							})}
							· {formatBytes(uploading.received, locale)} / {formatBytes(
								uploading.total,
								locale
							)}
						</p>
						<div>
							<Button
								type="button"
								variant="ghost"
								size="sm"
								loading={cancelling}
								onclick={cancelUpload}
								data-restore-cancel
							>
								{m.restore_source_upload_cancel()}
							</Button>
						</div>
					</div>
				{:else}
					{#if pick?.kind === 'upload' && bucket.kind !== 'done'}
						<p class="mt-2 flex items-center gap-2 text-sm" data-restore-uploaded>
							<CircleCheckIcon class="size-4 text-success" aria-hidden="true" />
							{m.restore_source_upload_done({ name: pick.name })}
						</p>
					{/if}
					<!-- Once this file is sent, the server's upload is that one: no "interrupted" note left over. -->
					{const partial = $derived(pick?.kind === 'upload' ? null : resumable(info))}
					{#if partial}
						<p class="mt-2 text-sm text-muted-foreground" data-restore-resume>
							{m.restore_source_upload_resume({
								received: formatBytes(partial.received, locale),
								size: formatBytes(partial.size, locale)
							})}
						</p>
					{/if}
					<label
						class="mt-2 inline-flex min-h-10 cursor-pointer items-center gap-2 rounded-md border border-border-strong bg-secondary px-3 text-sm font-semibold focus-within:ring-[3px] focus-within:ring-ring/40 hover:bg-accent"
					>
						<FileUpIcon class="size-4" aria-hidden="true" />
						{m.restore_source_upload_choose()}
						<input
							type="file"
							class="sr-only"
							accept=".orrby"
							onchange={chooseFile}
							data-restore-file
						/>
					</label>
				{/if}
				{#if uploadProblem}
					<p
						role="alert"
						class="mt-2 text-sm text-destructive"
						data-restore-upload-problem
					>
						{uploadProblem}
					</p>
				{/if}
			</section>

			<RestoreFromBucket
				{run}
				{info}
				onstate={(state) => (info = state)}
				onpick={(upload) => {
					// The archive is whole on the server: it is what the restore reads. Abandoned: nothing is picked.
					if (upload) pick = { kind: 'upload', id: upload.id, name: upload.name };
					else if (pick?.kind === 'upload') pick = null;
				}}
			/>
		{/if}
		{#if problem}
			<p
				role="alert"
				class="mt-4 flex items-start gap-2 rounded-lg bg-destructive-soft p-3 text-destructive"
				data-restore-problem
			>
				<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
				<span>{problem}</span>
			</p>
		{/if}
		<div class="mt-8 flex items-center justify-between gap-3">
			<Button type="button" variant="ghost" onclick={onback}>{m.action_back()}</Button>
			<Button
				type="button"
				disabled={pick === null || uploading !== null || bucketRunning}
				loading={busy}
				onclick={continueFromSource}
				data-restore-continue
			>
				{m.action_continue()}
			</Button>
		</div>
	{:else if stage === 'passphrase'}
		<form
			novalidate
			onsubmit={(event) => {
				event.preventDefault();
				void readSummary();
			}}
		>
			<h2 id="restore-title" tabindex="-1" class="text-xl font-bold outline-none">
				{m.restore_passphrase_title()}
			</h2>
			<p class="mt-1 text-muted-foreground">{m.restore_passphrase_intro()}</p>
			<p class="mt-3 font-mono text-sm [overflow-wrap:anywhere] text-muted-foreground">
				{pickedName}
			</p>
			{#if problem}
				<p
					id="restore-problem"
					role="alert"
					class="mt-5 flex items-start gap-2 rounded-lg bg-destructive-soft p-3 text-destructive"
					data-restore-problem
				>
					<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
					<span>{problem}</span>
				</p>
			{/if}
			<Field
				id="restore-passphrase"
				class="mt-5"
				label={m.restore_passphrase_label()}
				bind:value={passphrase}
				password
				autocomplete="off"
				aria-describedby={problem ? 'restore-problem' : undefined}
				data-autofocus=""
				oninput={() => (problem = null)}
			/>
			<div class="mt-8 flex items-center justify-between gap-3">
				<Button type="button" variant="ghost" disabled={busy} onclick={() => go('source')}>
					{m.action_back()}
				</Button>
				<Button type="submit" loading={busy}>{m.action_continue()}</Button>
			</div>
		</form>
	{:else if stage === 'summary' && summary}
		<h2 id="restore-title" tabindex="-1" class="text-xl font-bold outline-none">
			{m.restore_summary_title()}
		</h2>
		<dl
			class="mt-4 divide-y divide-border rounded-lg border border-border bg-card"
			data-restore-summary
		>
			{#each rows as [label, value] (label)}
				<div class="flex flex-wrap justify-between gap-x-4 gap-y-1 px-4 py-2.5">
					<dt class="text-muted-foreground">{label}</dt>
					<dd class="font-semibold tabular-nums">{value}</dd>
				</div>
			{/each}
		</dl>
		{#if summary.mounts.length > 0}
			<section class="mt-4" aria-labelledby="restore-mounts-title">
				<h3 id="restore-mounts-title" class="font-semibold">
					{m.restore_summary_mounts()}
				</h3>
				<ul class="mt-2 flex flex-col gap-2" data-restore-mounts>
					{#each summary.mounts as mount (mount.path)}
						<li class="rounded-lg border border-border p-3 text-sm">
							<span class="font-semibold">{mount.name}</span>
							<code class="ml-2 font-mono">{mount.path}</code>
							{#if mount.present}
								<span
									class="block text-muted-foreground"
									data-mount-state="present"
								>
									{m.restore_summary_mount_present()}
								</span>
							{:else}
								<span class="block text-warning" data-mount-state="absent">
									{m.restore_summary_mount_absent()}
								</span>
							{/if}
						</li>
					{/each}
				</ul>
				<p class="mt-2 text-sm text-muted-foreground">{m.restore_summary_note()}</p>
			</section>
		{/if}
		{#if openArchive}
			<p
				class="mt-4 flex items-start gap-2 rounded-lg bg-warning-soft p-3 text-sm"
				data-restore-open-archive
			>
				<CircleAlertIcon class="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
				<span>{m.restore_no_passphrase_done()}</span>
			</p>
		{/if}
		{#if addressFromEnv}
			<p class="mt-4 rounded-lg bg-secondary p-3 text-sm" data-restore-address-env>
				{m.restore_address_env({ address: location.origin })}
			</p>
		{/if}
		{#if address}
			<fieldset
				class="mt-4 flex min-w-0 flex-col gap-2 rounded-lg border border-border p-3"
				data-restore-address
			>
				<legend class="px-1 font-semibold">{m.restore_address_title()}</legend>
				<p class="text-sm text-muted-foreground">
					{m.restore_address_text({ backup: address.backup, page: address.page })}
				</p>
				<label
					class="flex cursor-pointer items-start gap-3 rounded-lg border border-border-strong p-3 has-checked:border-primary has-checked:bg-primary-soft"
				>
					<input
						type="radio"
						name="restore-address"
						class="mt-1 size-4 accent-primary"
						value="keep"
						checked={addressPick === 'keep'}
						onchange={() => (addressPick = 'keep')}
						aria-describedby="restore-address-keep-hint"
						data-restore-address-keep
					/>
					<span class="min-w-0 font-semibold [overflow-wrap:anywhere]">
						{m.restore_address_keep({ address: address.backup })}
					</span>
				</label>
				<div
					id="restore-address-keep-hint"
					class="flex min-w-0 flex-col gap-2 text-sm"
					data-restore-address-hint
				>
					<p class="text-muted-foreground">{m.restore_address_keep_hint()}</p>
					<CommandBlock command={RESET_COMMAND} label={m.admin_address_copy_command()} />
					<CommandBlock
						command={RESET_COMMAND_DOCKER}
						label={m.admin_address_copy_docker()}
					/>
				</div>
				<label
					class="flex cursor-pointer items-start gap-3 rounded-lg border border-border-strong p-3 has-checked:border-primary has-checked:bg-primary-soft"
				>
					<input
						type="radio"
						name="restore-address"
						class="mt-1 size-4 accent-primary"
						value="page"
						checked={addressPick === 'page'}
						onchange={() => (addressPick = 'page')}
						data-restore-address-page
					/>
					<span class="min-w-0 font-semibold [overflow-wrap:anywhere]">
						{m.restore_address_use({ address: address.page })}
					</span>
				</label>
			</fieldset>
		{/if}
		{#if summary.will_migrate}
			<p class="mt-4 rounded-lg bg-secondary p-3 text-sm" data-restore-migrate>
				{m.restore_summary_migrate()}
			</p>
		{/if}
		{#if problem}
			<p
				role="alert"
				class="mt-4 flex items-start gap-2 rounded-lg bg-destructive-soft p-3 text-destructive"
				data-restore-problem
			>
				<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
				<span>{problem}</span>
			</p>
		{/if}
		{#if canFallBack && problemCode === 'restore_storage_unreachable'}
			<div class="mt-3 flex flex-col items-start gap-2 text-sm" data-restore-fallback-box>
				<p>{m.restore_fallback_text()}</p>
				<Button
					type="button"
					variant="secondary"
					onclick={() => {
						fallback = true;
						problem = null;
						problemCode = '';
						confirmOpen = true;
					}}
					data-restore-fallback
				>
					{m.restore_fallback_local()}
				</Button>
			</div>
		{/if}
		{#if fallback}
			<p class="mt-3 rounded-lg bg-secondary p-3 text-sm" data-restore-fallback-note>
				{m.restore_summary_storage_local()}
			</p>
		{/if}
		<div class="mt-8 flex items-center justify-between gap-3">
			<Button
				type="button"
				variant="ghost"
				onclick={() => go(openArchive ? 'source' : 'passphrase')}
			>
				{m.action_back()}
			</Button>
			<Button type="button" onclick={() => (confirmOpen = true)} data-restore-run>
				{m.restore_run_button()}
			</Button>
		</div>
		<RestoreConfirmDialog bind:open={confirmOpen} {busy} onconfirm={start} />
	{:else if stage === 'running'}
		<h2 id="restore-title" tabindex="-1" class="text-xl font-bold outline-none">
			{m.restore_running_title()}
		</h2>
		<p class="mt-1 text-muted-foreground">{m.restore_running_text()}</p>
		<div class="mt-5" data-restore-running>
			{#if job}
				<ProgressPanel progress={job} title={m.restore_running_title()} />
			{:else}
				<Progress aria-label={m.restore_running_title()} class="max-w-xl" />
			{/if}
		</div>
	{:else if stage === 'done'}
		<div class="flex flex-col items-center gap-3 py-4 text-center" data-restore-done>
			<CircleCheckIcon class="size-12 text-success" aria-hidden="true" />
			<h2 id="restore-title" tabindex="-1" class="text-2xl font-bold outline-none">
				{m.restore_done_title()}
			</h2>
			<p class="max-w-sm text-muted-foreground" role="status">
				{#if waiting === 'waiting'}
					{m.restore_done_waiting()}
				{:else if waiting === 'ready'}
					{m.restore_done_ready()}
					<!-- Said to a screen reader only: the button is in plain sight. -->
					<span class="sr-only">{m.restore_done_ready_button()}</span>
				{:else}
					{m.restore_done_slow()}
				{/if}
			</p>
			{#if waiting === 'waiting'}
				<Progress aria-label={m.restore_done_waiting()} class="max-w-xs" />
			{/if}
			{#if waiting !== 'waiting'}
				<Button class="mt-3" onclick={onready} data-restore-open>
					{m.restore_done_open()}
				</Button>
			{/if}
		</div>
	{:else if stage === 'failed'}
		<div class="flex flex-col gap-3" data-restore-failed>
			<h2 id="restore-title" tabindex="-1" class="text-xl font-bold outline-none">
				{m.restore_failed_title()}
			</h2>
			<p
				role="alert"
				class="flex items-start gap-2 rounded-lg bg-destructive-soft p-3 text-destructive"
			>
				<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
				<span>{restoreErrorText(job?.error?.code ?? '')}</span>
			</p>
			<p class="text-muted-foreground">{m.restore_failed_text()}</p>
			{#if canFallBack && job?.error?.code === 'restore_storage_unreachable'}
				<div class="flex flex-col items-start gap-2 text-sm">
					<p>{m.restore_fallback_text()}</p>
					<Button
						type="button"
						variant="secondary"
						onclick={() => {
							fallback = true;
							job = null;
							go(openArchive && summary ? 'summary' : 'passphrase');
						}}
						data-restore-fallback
					>
						{m.restore_fallback_local()}
					</Button>
				</div>
			{/if}
			<div class="mt-4 flex items-center justify-between gap-3">
				<Button type="button" variant="ghost" onclick={onback}>
					{m.restore_failed_back()}
				</Button>
				<Button
					type="button"
					onclick={() => {
						job = null;
						// An archive without a passphrase has nothing to type again: back to its summary.
						go(openArchive && summary ? 'summary' : 'passphrase');
					}}
					data-restore-retry
				>
					{m.restore_failed_retry()}
				</Button>
			</div>
		</div>
	{/if}
</div>
