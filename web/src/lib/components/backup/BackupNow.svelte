<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import DownloadIcon from '@lucide/svelte/icons/download';
	import { onDestroy } from 'svelte';
	import {
		MIN_PASSPHRASE,
		passphraseLength,
		passphraseProblem
	} from '#lib/account/data/rules.ts';
	import { api } from '#lib/api/index.ts';
	import { ApiError } from '#lib/api/client.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { backupNowReady, frameErrorCode } from '#lib/serverbackup/rules.ts';
	import type { BackupEstimate } from '#lib/serverbackup/types.ts';

	/*
	 * "Back up now": the passphrase twice, then the archive downloaded as it
	 * is made. Like the personal export (account/data/ExportBlock.svelte) it
	 * goes by a real form into a hidden frame, so the browser saves the
	 * answer as it arrives and nothing is held in memory; only `passphrase`
	 * is sent, and both fields are emptied once the form is on its way. The
	 * recent confirmation is asked first, by a call whose answer can be read
	 * (`api.serverBackup.confirmDownload`): the answer of a form cannot.
	 * 1.8 (#94): a box "without a passphrase", never kept from one visit to
	 * the next, sends `no_passphrase=1` and no passphrase (the fields are
	 * emptied and greyed); the server then writes a file whose key is in the
	 * clear, and the warning says what that means. The box does not save
	 * anything: it goes with this one download.
	 * What the server refuses before the first byte is a JSON page in the
	 * frame, of the same origin: read from there, `backup_running` is said
	 * calmly, any other refusal as a failure.
	 */
	let {
		estimate,
		running = false,
		onstarted = () => {}
	}: {
		estimate: BackupEstimate;
		/** Another backup runs: nothing can start. */
		running?: boolean;
		/** The server accepted the form: the page looks at its state again. */
		onstarted?: () => void;
	} = $props();

	const FRAME = 'orrby-backup-frame';
	/** How long the button stays off after a send: a second click would meet `backup_running` (409). */
	const LOCK_MS = 10_000;

	const locale = getLocale();
	let passphrase = $state('');
	let confirmation = $state('');
	let noPassphrase = $state(false);
	let locked = $state(false);
	let asking = $state(false);
	/** `started`: said under the button; `calm`: a backup was already running; `failed`: any other refusal. */
	let sent = $state<'started' | 'calm' | 'failed' | 'cancelled' | null>(null);
	let timer: ReturnType<typeof setTimeout> | undefined;
	let form = $state<HTMLFormElement>();
	let frame = $state<HTMLIFrameElement>();

	const problem = $derived(noPassphrase ? null : passphraseProblem(passphrase, confirmation));
	const localError = $derived(
		problem === 'too_short'
			? m.my_data_err_too_short()
			: problem === 'invalid'
				? m.my_data_err_invalid()
				: problem === 'mismatch'
					? m.my_data_err_mismatch()
					: null
	);
	const ready = $derived(
		!locked && !running && backupNowReady(passphrase, confirmation, noPassphrase)
	);

	/** The confirmation first (a window when it is old), then the form goes on by itself. */
	async function submit(event: SubmitEvent) {
		event.preventDefault();
		if (!ready || asking) return;
		asking = true;
		sent = null;
		try {
			await api.serverBackup.confirmDownload();
		} catch (error) {
			sent = error instanceof ApiError && error.code === 'cancelled' ? 'cancelled' : 'failed';
			asking = false;
			return;
		}
		asking = false;
		locked = true;
		sent = 'started';
		clearTimeout(timer);
		timer = setTimeout(() => (locked = false), LOCK_MS);
		// The browser reads the fields when the form is submitted: clear them right after.
		form?.submit();
		setTimeout(() => {
			passphrase = confirmation = '';
		}, 0);
		onstarted();
	}

	/** The frame loads a page only when the server answered with something that is not a download. */
	function frameLoaded() {
		if (sent !== 'started') return;
		let code: string | null;
		try {
			code = frameErrorCode(frame?.contentDocument);
		} catch {
			code = null;
		}
		sent = code === 'backup_running' ? 'calm' : 'failed';
		clearTimeout(timer);
		locked = false;
		onstarted();
	}

	onDestroy(() => clearTimeout(timer));
</script>

<section class="flex flex-col gap-3" aria-labelledby="backup-now-title" data-backup-now>
	<h3 id="backup-now-title" class="text-lg font-semibold">{m.backup_now_title()}</h3>
	<p class="text-muted-foreground" data-backup-now-text>
		{noPassphrase ? m.backup_now_text_clear() : m.backup_now_text()}
	</p>
	<div class="grid gap-3 sm:grid-cols-2">
		<div class="rounded-lg border border-border p-3 text-sm">
			<p class="font-semibold">{m.backup_contains_yes_title()}</p>
			<p class="mt-1 text-muted-foreground">{m.backup_contains_yes()}</p>
		</div>
		<div class="rounded-lg border border-border p-3 text-sm">
			<p class="font-semibold">{m.backup_contains_no_title()}</p>
			<p class="mt-1 text-muted-foreground">{m.backup_contains_no()}</p>
		</div>
	</div>
	{#if !noPassphrase}
		<p class="rounded-lg bg-warning-soft p-3 text-sm" data-backup-lost>
			{m.backup_lost_warning()}
		</p>
	{/if}
	<p class="text-sm text-muted-foreground" data-backup-estimate>
		{m.backup_estimate({
			size: formatBytes(estimate.database_bytes + estimate.object_bytes, locale)
		})}
	</p>
	<form
		bind:this={form}
		class="flex max-w-md flex-col gap-3"
		method="post"
		action={api.serverBackup.downloadUrl()}
		target={FRAME}
		onsubmit={submit}
		novalidate
		data-backup-form
	>
		<Field
			id="backup-passphrase"
			name="passphrase"
			label={m.my_data_passphrase()}
			bind:value={passphrase}
			password
			autocomplete="new-password"
			hint={noPassphrase
				? undefined
				: m.my_data_passphrase_count({
						count: passphraseLength(passphrase),
						min: MIN_PASSPHRASE
					}) +
					'. ' +
					m.backup_passphrase_advised()}
			error={problem === 'mismatch' ? null : localError}
			disabled={noPassphrase}
		/>
		<Field
			id="backup-passphrase-confirm"
			label={m.my_data_passphrase_confirm()}
			bind:value={confirmation}
			password
			autocomplete="new-password"
			error={problem === 'mismatch' ? localError : null}
			disabled={noPassphrase}
		/>
		<label class="flex cursor-pointer items-start gap-3 text-sm" data-backup-open-label>
			<input
				type="checkbox"
				name="no_passphrase"
				value="1"
				class="mt-1 size-4 accent-primary"
				checked={noPassphrase}
				onchange={(event) => {
					noPassphrase = event.currentTarget.checked;
					if (noPassphrase) passphrase = confirmation = '';
				}}
				aria-describedby="backup-open-warning"
				data-backup-open
			/>
			<span class="font-medium">{m.backup_no_passphrase_option()}</span>
		</label>
		<div id="backup-open-warning" role="status">
			{#if noPassphrase}
				<p
					class="flex items-start gap-2 rounded-lg bg-warning-soft p-3 text-sm"
					data-backup-open-warning
				>
					<CircleAlertIcon
						class="mt-0.5 size-4 shrink-0 text-warning"
						aria-hidden="true"
					/>
					<span>{m.backup_no_passphrase_warning()}</span>
				</p>
			{/if}
		</div>
		<div>
			<Button
				type="submit"
				variant="primary"
				disabled={!ready}
				loading={locked || asking}
				data-backup-download
			>
				<DownloadIcon aria-hidden="true" />
				{locked || asking
					? m.backup_download_busy()
					: noPassphrase
						? m.backup_no_passphrase_button()
						: m.backup_download_button()}
			</Button>
		</div>
	</form>
	<!-- The live region is there before the click, so that its text is announced. -->
	<div role="status" data-backup-status>
		{#if running && sent === null}
			<p class="text-sm text-muted-foreground" data-backup-sent="calm">
				{m.backup_download_running_note()}
			</p>
		{:else if sent === 'started'}
			<p class="text-sm text-muted-foreground" data-backup-sent="started">
				{m.backup_download_starting()}
			</p>
		{:else if sent === 'calm'}
			<p class="text-sm text-muted-foreground" data-backup-sent="calm">
				{m.backup_download_running_note()}
			</p>
		{:else if sent === 'cancelled'}
			<p class="text-sm text-muted-foreground" data-backup-sent="cancelled">
				{m.backup_download_confirm_cancelled()}
			</p>
		{/if}
	</div>
	{#if sent === 'failed'}
		<p role="alert" class="text-sm text-destructive" data-backup-sent="failed">
			{m.backup_download_failed()}
		</p>
	{/if}
	<iframe bind:this={frame} name={FRAME} title="" hidden aria-hidden="true" onload={frameLoaded}
	></iframe>
</section>
