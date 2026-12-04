<script lang="ts">
	import DownloadIcon from '@lucide/svelte/icons/download';
	import { onDestroy } from 'svelte';
	import { api } from '#lib/api/index.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		canExportProtected,
		MIN_PASSPHRASE,
		passphraseLength,
		passphraseProblem
	} from './rules.ts';

	/*
	 * "Export all my data": a link that downloads the archive as it is made
	 * (GET), or, with a passphrase twice, the protected archive (POST). The
	 * protected one goes by a real form submitted into a hidden frame
	 * (owner's decision, 2026-12-04): the archive can be tens of GB, and the
	 * browser saves a form's answer as it arrives, where a fetch would hold
	 * all of it in memory. The page stays where it is. The refusals that can
	 * still come after the local check (a busy server, an export already
	 * running) are in the frame and cannot be read, so the page says what to
	 * do when nothing starts. With the exports off (the administrator's
	 * switch, `session.canExport`) there is no button.
	 */
	const FRAME = 'orrby-export-frame';
	/** How long the button stays off: a second click would meet `export_running` (409). */
	const LOCK_MS = 10_000;

	let protect = $state(false);
	let passphrase = $state('');
	let confirmation = $state('');
	/** The button is off for a while after a send. */
	let locked = $state(false);
	/** `started`: said under the button; `failed`: the frame loaded a page, which is never a download. */
	let sent = $state<'started' | 'failed' | null>(null);
	let timer: ReturnType<typeof setTimeout> | undefined;

	const problem = $derived(passphraseProblem(passphrase, confirmation));
	const localError = $derived(
		problem === 'too_short'
			? m.my_data_err_too_short()
			: problem === 'invalid'
				? m.my_data_err_invalid()
				: problem === 'mismatch'
					? m.my_data_err_mismatch()
					: null
	);
	const ready = $derived(!locked && canExportProtected(passphrase, confirmation));

	function submit(event: SubmitEvent) {
		// The form goes on by itself when the local check passes; else it stays.
		if (!ready) {
			event.preventDefault();
			return;
		}
		locked = true;
		sent = 'started';
		clearTimeout(timer);
		timer = setTimeout(() => (locked = false), LOCK_MS);
		// The browser reads the fields once this handler is over: clear them after.
		setTimeout(() => {
			passphrase = confirmation = '';
		}, 0);
	}

	/** The frame loads a page only when the server answered with something that is not a download. */
	function frameLoaded() {
		if (sent === 'started') sent = 'failed';
	}

	onDestroy(() => clearTimeout(timer));
</script>

<div class="mt-4" data-export-block>
	<h3 class="font-semibold">{m.my_data_export_title()}</h3>
	{#if !session.canExport}
		<p class="mt-1 text-sm text-muted-foreground" data-export-off>{m.my_data_export_off()}</p>
	{:else}
		<p class="mt-1 text-sm text-muted-foreground">{m.my_data_export_text()}</p>
		<label class="mt-3 flex items-center gap-2 text-sm font-medium">
			<input type="checkbox" class="size-4 accent-primary" bind:checked={protect} />
			{m.my_data_protect()}
		</label>
		{#if protect}
			<form
				class="mt-3 flex max-w-md flex-col gap-3"
				method="post"
				action={api.myData.exportUrl()}
				target={FRAME}
				onsubmit={submit}
				novalidate
				data-export-form
			>
				<p class="text-sm text-muted-foreground" id="my-data-protect-help">
					{m.my_data_protect_help()}
				</p>
				<Field
					id="my-data-passphrase"
					name="passphrase"
					label={m.my_data_passphrase()}
					bind:value={passphrase}
					password
					autocomplete="new-password"
					aria-describedby="my-data-protect-help"
					hint={m.my_data_passphrase_count({
						count: passphraseLength(passphrase),
						min: MIN_PASSPHRASE
					})}
					error={problem === 'mismatch' ? null : localError}
				/>
				<Field
					id="my-data-passphrase-confirm"
					label={m.my_data_passphrase_confirm()}
					bind:value={confirmation}
					password
					autocomplete="new-password"
					error={problem === 'mismatch' ? localError : null}
				/>
				<div>
					<Button type="submit" variant="primary" disabled={!ready} loading={locked}>
						<DownloadIcon aria-hidden="true" />
						{locked ? m.my_data_exporting() : m.my_data_export_protected_button()}
					</Button>
				</div>
			</form>
		{:else}
			<div class="mt-3">
				<Button
					href={api.myData.exportUrl()}
					download
					data-sveltekit-reload
					variant="primary"
					data-export="archive"
				>
					<DownloadIcon aria-hidden="true" />
					{m.my_data_export_button()}
				</Button>
			</div>
		{/if}
		<!-- The live region is there before the click, so that its text is announced. -->
		<div role="status" data-export-status>
			{#if sent === 'started'}
				<p class="mt-3 text-sm text-muted-foreground" data-export-sent="started">
					{m.my_data_export_starting()}
				</p>
			{/if}
		</div>
		{#if sent === 'failed'}
			<p role="alert" class="mt-3 text-sm text-warning" data-export-sent="failed">
				{m.my_data_export_failed()}
			</p>
		{/if}
		{#if protect}
			<iframe name={FRAME} title="" hidden aria-hidden="true" onload={frameLoaded}></iframe>
		{/if}
	{/if}
</div>
