<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import CircleCheckIcon from '@lucide/svelte/icons/circle-check';
	import CloudDownloadIcon from '@lucide/svelte/icons/cloud-download';
	import { tick, untrack } from 'svelte';
	import { api, ApiError } from '#lib/api/index.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import S3Fields, { type S3Key, type S3Values } from '#lib/components/storage/S3Fields.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Progress } from '#lib/components/ui/progress/index.ts';
	import { formatBytes, formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		offsiteProblemText,
		restoreS3ReasonText,
		validateBucketForm
	} from '#lib/serverbackup/offsite.ts';
	import {
		bucketValuesOf,
		bucketView,
		JOB_POLL_MS,
		terminateRestoreUpload
	} from '#lib/serverbackup/restore.ts';
	import { percentOf, restoreErrorText } from '#lib/serverbackup/rules.ts';
	import type { BackupArchive, RestoreState } from '#lib/serverbackup/types.ts';

	/*
	 * The third source of the restore at setup: a backup copied to an S3
	 * bucket (the off-site copy). The person gives the bucket and a key (a
	 * read-only key is enough), Orrby lists the backups, the person picks one
	 * and the server downloads it into its own upload: from there the restore
	 * is the one of a file (passphrase, summary, restore). The keys live in
	 * the two fields only, until the call is made, then they are emptied: the
	 * server keeps them in memory for the download alone. When Orrby restarts
	 * during the download, the page shows what was received and asks for the
	 * keys again, the rest being filled in from what the server says; the same
	 * call continues at the byte where it stopped. "Abandon" deletes the upload
	 * (the tus termination), which stops the download first.
	 */
	let {
		run,
		info,
		onstate,
		onpick
	}: {
		/** A call with the setup code (the wizard handles a refused code). */
		run: <T>(call: (code: string) => Promise<T>) => Promise<T>;
		/** What GET /setup/restore said last. */
		info: RestoreState;
		/** A newer answer of GET /setup/restore: the wizard keeps it. */
		onstate: (state: RestoreState) => void;
		/** The archive is fully on the server (the upload to restore from), or the upload was abandoned (null). */
		onpick: (upload: { id: string; name: string } | null) => void;
	} = $props();

	const locale = getLocale();
	const view = $derived(bucketView(info));

	let open = $state(false);
	let values = $state<S3Values>({ ...bucketValuesOf(null), prefix: 'orrby-backups/' });
	let errors = $state<Partial<Record<S3Key, string>>>({});
	let problem = $state<string | null>(null);
	let listing = $state(false);
	let starting = $state(false);
	let abandoning = $state(false);
	let archives = $state<BackupArchive[] | null>(null);
	let truncated = $state(false);
	let chosen = $state<string | null>(null);
	let container = $state<HTMLElement>();

	/** The body of the calls: what is typed, with no key left over from before. */
	const s3 = () => ({
		endpoint: values.endpoint.trim(),
		region: values.region.trim(),
		bucket: values.bucket.trim(),
		prefix: (values.prefix ?? '').trim(),
		accessKey: values.accessKey,
		secretKey: values.secretKey,
		pathStyle: values.pathStyle
	});

	function typed(key: S3Key | 'pathStyle') {
		if (key !== 'pathStyle') delete errors[key];
		problem = null;
		// What was listed belongs to the old address.
		archives = null;
		chosen = null;
	}

	/** The words of a refused call; a code the wizard already handles (a lost setup code) says nothing. */
	function say(error: unknown): void {
		if (!(error instanceof ApiError)) {
			problem = m.restore_err_generic();
			return;
		}
		if (
			error.code === 'setup_code_invalid' ||
			error.code === 'setup_code_expired' ||
			error.code === 'setup_done'
		)
			return;
		if (error.code === 'validation') {
			const found: Partial<Record<S3Key, string>> = {};
			for (const [name, reason] of Object.entries(error.fields ?? {})) {
				const key = name.replace(/^s3\./, '') as S3Key;
				if (
					['endpoint', 'region', 'bucket', 'prefix', 'accessKey', 'secretKey'].includes(
						key
					)
				) {
					found[key] = offsiteProblemText(key, String(reason));
				}
			}
			errors = found;
			problem = m.restore_bucket_fields();
			return;
		}
		problem =
			error.code === 'restore_s3_unreachable'
				? restoreS3ReasonText(error.details?.reason)
				: restoreErrorText(error.code);
	}

	/** Checks the form in the browser; true when it can be sent. */
	function checked(): boolean {
		const found = validateBucketForm(values);
		errors = Object.fromEntries(
			Object.entries(found).map(([key, why]) => [
				key,
				offsiteProblemText(key as S3Key, String(why))
			])
		);
		problem = null;
		return Object.keys(found).length === 0;
	}

	async function refresh() {
		onstate(await run((code) => api.serverBackup.restoreState(code)));
	}

	async function list() {
		if (!checked()) return;
		listing = true;
		archives = null;
		chosen = null;
		try {
			const answer = await run((code) => api.serverBackup.restoreS3List(code, { s3: s3() }));
			archives = answer.archives;
			truncated = answer.truncated;
			await tick();
			container?.querySelector<HTMLElement>('[data-bucket-archive]')?.focus();
		} catch (error) {
			say(error);
		} finally {
			listing = false;
		}
	}

	/** Starts the download of `name`, or continues the one that stopped: the same call. */
	async function download(name: string) {
		if (!checked()) return;
		starting = true;
		try {
			await run((code) => api.serverBackup.restoreS3Download(code, { s3: s3(), name }));
			// The server holds the keys now, for this download only: they leave the page.
			values.accessKey = '';
			values.secretKey = '';
			archives = null;
			chosen = null;
			await refresh();
		} catch (error) {
			say(error);
			// A refused start can still change what the server holds (a download that ended): read it again.
			void refresh().catch(() => {});
		} finally {
			starting = false;
		}
	}

	async function abandon(id: string) {
		abandoning = true;
		problem = null;
		try {
			const failure = await run((code) =>
				terminateRestoreUpload(api.serverBackup.restoreUploadEndpoint(), id, () => code)
			);
			if (failure) {
				problem = m.restore_bucket_abandon_failed({
					reason:
						failure.status === 0
							? m.err_network()
							: restoreErrorText(failure.code ?? '')
				});
				return;
			}
			onpick(null);
			await refresh();
		} catch (error) {
			say(error);
		} finally {
			abandoning = false;
		}
	}

	/*
	 * The download runs on the server: the page asks how far it is, at once
	 * and then every JOB_POLL_MS, only while it runs. The effect depends on a
	 * boolean, not on `view` (a new object at each answer): an answer does not
	 * restart the loop.
	 */
	const running = $derived(view.kind === 'running');
	$effect(() => {
		if (!running) return;
		let stopped = false;
		let timer: ReturnType<typeof setTimeout> | undefined;
		const poll = async () => {
			try {
				const state = await run((code) => api.serverBackup.restoreState(code));
				if (!stopped) onstate(state);
			} catch {
				// A bad moment, or a code the wizard handles: ask again.
			}
			if (!stopped) timer = setTimeout(() => void poll(), JOB_POLL_MS);
		};
		void poll();
		return () => {
			stopped = true;
			clearTimeout(timer);
		};
	});

	/* The archive is whole: it becomes what the wizard restores from. */
	let reported = '';
	$effect(() => {
		if (view.kind !== 'done') return;
		const { id, name } = view.upload;
		if (reported === id) return;
		reported = id;
		untrack(() => onpick({ id, name }));
	});

	/* A download left half-way: the form shows its bucket, only the keys are typed again. */
	let filledFor = '';
	$effect(() => {
		if (view.kind !== 'resume') return;
		const id = view.upload.id;
		if (filledFor === id) return;
		filledFor = id;
		untrack(() => {
			values = bucketValuesOf(view.upload);
			errors = {};
			problem = null;
		});
	});

	const percent = $derived(
		view.kind === 'running' ? percentOf(view.upload.received, view.upload.size) : 0
	);
	const keyError = (key: 'accessKey' | 'secretKey') => errors[key] ?? null;
</script>

<section
	class="mt-6"
	aria-labelledby="restore-bucket-title"
	bind:this={container}
	data-restore-bucket
>
	<h3 id="restore-bucket-title" class="font-semibold">{m.restore_source_bucket()}</h3>

	{#if view.kind === 'done'}
		<p class="mt-2 flex items-center gap-2 text-sm" role="status" data-bucket-done>
			<CircleCheckIcon class="size-4 text-success" aria-hidden="true" />
			{m.restore_bucket_done({ name: view.upload.name })}
		</p>
		<div class="mt-2">
			<Button
				type="button"
				variant="ghost"
				size="sm"
				loading={abandoning}
				onclick={() => abandon(view.upload.id)}
				data-bucket-abandon
			>
				{m.restore_bucket_abandon()}
			</Button>
		</div>
	{:else if view.kind === 'running'}
		<div class="mt-2 flex flex-col gap-2" data-bucket-running>
			<!-- The one live region: said once when the download starts, never again as the bytes grow. -->
			<p class="text-sm" role="status">
				{m.restore_bucket_downloading({ name: view.upload.name })}
			</p>
			<Progress
				value={percent}
				aria-label={m.restore_bucket_downloading({ name: view.upload.name })}
				class="max-w-xl"
			/>
			<p class="text-sm text-muted-foreground tabular-nums" data-bucket-bytes>
				{m.restore_source_upload_percent({ percent })}
				· {formatBytes(view.upload.received, locale)} / {formatBytes(
					view.upload.size,
					locale
				)}
			</p>
			<div>
				<Button
					type="button"
					variant="ghost"
					size="sm"
					loading={abandoning}
					onclick={() => abandon(view.upload.id)}
					data-bucket-abandon
				>
					{m.restore_bucket_abandon()}
				</Button>
			</div>
		</div>
	{:else if view.kind === 'resume'}
		<form
			class="mt-2 flex max-w-xl flex-col gap-3"
			novalidate
			onsubmit={(event) => {
				event.preventDefault();
				void download(view.upload.name);
			}}
			data-bucket-resume
		>
			<p class="font-semibold">
				{view.reason === 'failed'
					? m.restore_bucket_failed_title()
					: m.restore_bucket_resume_title()}
			</p>
			{#if view.reason === 'failed' && view.error}
				<p
					role="alert"
					class="flex items-start gap-2 rounded-lg bg-destructive-soft p-3 text-sm text-destructive"
					data-bucket-failed={view.error.code}
				>
					<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
					<span>
						{view.error.code === 'restore_s3_unreachable'
							? restoreS3ReasonText(view.error.reason)
							: restoreErrorText(view.error.code)}
					</span>
				</p>
			{/if}
			<p class="text-sm text-muted-foreground tabular-nums">
				{m.restore_bucket_resume_text({
					name: view.upload.name,
					received: formatBytes(view.upload.received, locale),
					size: formatBytes(view.upload.size, locale)
				})}
			</p>
			<p
				class="font-mono text-sm [overflow-wrap:anywhere] text-muted-foreground"
				data-bucket-where
			>
				{values.endpoint} · {values.bucket}{values.prefix ? ` · ${values.prefix}` : ''}
			</p>
			<div class="grid gap-4 sm:grid-cols-2">
				<Field
					id="restore-bucket-access-key"
					label={m.field_s3_access_key()}
					bind:value={values.accessKey}
					error={keyError('accessKey')}
					autocomplete="off"
					autocapitalize="none"
					spellcheck={false}
					oninput={() => typed('accessKey')}
					data-autofocus=""
				/>
				<Field
					id="restore-bucket-secret-key"
					label={m.field_s3_secret_key()}
					bind:value={values.secretKey}
					error={keyError('secretKey')}
					password
					autocomplete="off"
					oninput={() => typed('secretKey')}
				/>
			</div>
			{#if problem}
				<p role="alert" class="text-sm text-destructive" data-bucket-problem>{problem}</p>
			{/if}
			<div class="flex flex-wrap items-center gap-3">
				<Button type="submit" loading={starting} data-bucket-resume-run>
					<CloudDownloadIcon aria-hidden="true" />
					{starting ? m.restore_bucket_resume_busy() : m.restore_bucket_resume()}
				</Button>
				<Button
					type="button"
					variant="ghost"
					loading={abandoning}
					onclick={() => abandon(view.upload.id)}
					data-bucket-abandon
				>
					{m.restore_bucket_abandon()}
				</Button>
			</div>
		</form>
	{:else if !open}
		<p class="mt-1 text-sm text-muted-foreground">{m.restore_bucket_text()}</p>
		<Button
			type="button"
			variant="secondary"
			size="sm"
			class="mt-2"
			aria-expanded="false"
			onclick={() => (open = true)}
			data-bucket-open
		>
			{m.restore_bucket_open()}
		</Button>
	{:else}
		<p class="mt-1 text-sm text-muted-foreground">{m.restore_bucket_text()}</p>
		<form
			class="mt-3 flex max-w-xl flex-col gap-4"
			novalidate
			onsubmit={(event) => {
				event.preventDefault();
				void list();
			}}
			data-bucket-form
		>
			<div class="grid gap-4 sm:grid-cols-2">
				<S3Fields
					bind:values
					idPrefix="restore-bucket"
					errorFor={(key) => errors[key] ?? null}
					oninput={typed}
					prefixLabel={m.restore_bucket_prefix_label()}
					prefixHint={m.restore_bucket_prefix_hint()}
					prefixPlaceholder="orrby-backups/"
				/>
			</div>
			<div>
				<Button type="submit" variant="secondary" loading={listing} data-bucket-list>
					{listing ? m.restore_bucket_list_busy() : m.restore_bucket_list()}
				</Button>
			</div>
			{#if problem}
				<p
					role="alert"
					class="flex items-start gap-2 rounded-lg bg-destructive-soft p-3 text-sm text-destructive"
					data-bucket-problem
				>
					<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
					<span>{problem}</span>
				</p>
			{/if}
		</form>

		{#if archives}
			{#if archives.length === 0}
				<p class="mt-3 text-sm text-muted-foreground" data-bucket-empty>
					{m.restore_bucket_empty()}
				</p>
			{:else}
				<fieldset class="mt-3 flex max-w-xl flex-col gap-2">
					<legend class="sr-only">{m.restore_bucket_found_label()}</legend>
					{#each archives as archive (archive.name)}
						<label
							class="flex cursor-pointer items-start gap-3 rounded-lg border border-border-strong p-3 has-checked:border-primary has-checked:bg-primary-soft"
						>
							<input
								type="radio"
								name="restore-bucket-archive"
								class="mt-1 size-4 accent-primary"
								checked={chosen === archive.name}
								onchange={() => (chosen = archive.name)}
								data-bucket-archive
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
				{#if truncated}
					<p class="mt-2 text-sm text-muted-foreground">{m.restore_bucket_truncated()}</p>
				{/if}
				<div class="mt-3">
					<Button
						type="button"
						disabled={chosen === null}
						loading={starting}
						onclick={() => chosen && download(chosen)}
						data-bucket-download
					>
						<CloudDownloadIcon aria-hidden="true" />
						{starting ? m.restore_bucket_download_busy() : m.restore_bucket_download()}
					</Button>
				</div>
			{/if}
		{/if}
	{/if}
</section>
