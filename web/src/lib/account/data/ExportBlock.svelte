<script lang="ts">
	import DownloadIcon from '@lucide/svelte/icons/download';
	import { api, ApiError } from '#lib/api/index.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { saveBlob } from './download.ts';
	import {
		canExportProtected,
		MIN_PASSPHRASE,
		passphraseLength,
		passphraseProblem
	} from './rules.ts';
	import { exportErrorText } from './text.ts';

	/*
	 * "Export all my data": a link that downloads the archive as it is made
	 * (GET), or, with a passphrase twice, the protected archive (POST). A
	 * passphrase refused is said under its field; a busy server is a plain
	 * message to try again, not a red error. With the exports off (the
	 * administrator's switch, `session.canExport`) there is no button.
	 */
	let protect = $state(false);
	let passphrase = $state('');
	let confirmation = $state('');
	let busy = $state(false);
	let saved = $state(false);
	/** A refusal of the passphrase (under its field) or another one (under the button). */
	let fieldError = $state<string | null>(null);
	let notice = $state<{ text: string; kind: 'busy' | 'error' } | null>(null);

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
	const ready = $derived(!busy && canExportProtected(passphrase, confirmation));

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		if (!ready) return;
		busy = true;
		saved = false;
		fieldError = null;
		notice = null;
		try {
			const archive = await api.myData.exportProtected(passphrase);
			saveBlob(archive.blob, archive.filename);
			saved = true;
			passphrase = confirmation = '';
		} catch (error) {
			const code = error instanceof ApiError ? error.code : 'network';
			const text = exportErrorText({ code });
			if (code === 'passphrase_too_short' || code === 'passphrase_invalid') fieldError = text;
			else notice = { text, kind: code === 'busy' ? 'busy' : 'error' };
		} finally {
			busy = false;
		}
	}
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
			<form class="mt-3 flex max-w-md flex-col gap-3" onsubmit={submit} novalidate>
				<p class="text-sm text-muted-foreground" id="my-data-protect-help">
					{m.my_data_protect_help()}
				</p>
				<Field
					id="my-data-passphrase"
					label={m.my_data_passphrase()}
					bind:value={passphrase}
					password
					autocomplete="new-password"
					aria-describedby="my-data-protect-help"
					hint={m.my_data_passphrase_count({
						count: passphraseLength(passphrase),
						min: MIN_PASSPHRASE
					})}
					error={fieldError ?? (problem === 'mismatch' ? null : localError)}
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
					<Button type="submit" variant="primary" disabled={!ready} loading={busy}>
						<DownloadIcon aria-hidden="true" />
						{busy ? m.my_data_exporting() : m.my_data_export_protected_button()}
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
		{#if notice}
			<p
				role={notice.kind === 'busy' ? 'status' : 'alert'}
				class={[
					'mt-3 text-sm',
					notice.kind === 'busy' ? 'text-muted-foreground' : 'text-destructive'
				]}
				data-export-notice={notice.kind}
			>
				{notice.text}
			</p>
		{/if}
		{#if saved}
			<p role="status" class="mt-3 text-sm text-success" data-export-saved>
				{m.my_data_export_saved()}
			</p>
		{/if}
	{/if}
</div>
