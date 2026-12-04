<script lang="ts">
	import { api, ApiError } from '#lib/api/index.ts';
	import { isCancelled } from '#lib/api/client.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import ResultLists from './ResultLists.svelte';
	import { ADDON_FILES, fileFitsAddon, importableAddons, modeChoices } from './rules.ts';
	import { addonName, fileErrorText, resultCountsText } from './text.ts';
	import type { AddonImportResult, DataAddonId, ImportMode } from './types.ts';

	/*
	 * Import the file of one component (Notes .zip, Calendar or Reminders
	 * .ics): choose the component among the ones that are added, then the
	 * file. "Merge" and "Replace" only when the person already has data
	 * there (or it cannot be told: Calendar), else one "Import" button.
	 * "Replace" asks for the password and the code. The summary stays here.
	 */
	const addons = $derived(importableAddons(session.addons));
	let picked = $state<DataAddonId | null>(null);
	const addon = $derived(
		picked !== null && addons.includes(picked) ? picked : (addons[0] ?? null)
	);
	let hasData = $state<boolean | null>(null);
	let file = $state<File | null>(null);
	let mode = $state<ImportMode>('merge');
	let busy = $state(false);
	let wrongFile = $state(false);
	let error = $state<string | null>(null);
	let result = $state<{ addon: DataAddonId; value: AddonImportResult } | null>(null);
	let fileInput = $state<HTMLInputElement | null>(null);

	$effect(() => {
		const current = addon;
		hasData = null;
		if (current === null) return;
		let stale = false;
		void api.myData.hasData(current).then((value) => {
			if (!stale) hasData = value;
		});
		return () => {
			stale = true;
		};
	});

	const choices = $derived(modeChoices(hasData));
	const effectiveMode = $derived<ImportMode>(choices === 'single' ? 'merge' : mode);

	function select(id: DataAddonId) {
		picked = id;
		file = null;
		wrongFile = false;
		error = null;
		result = null;
	}

	function chooseFile(event: Event) {
		const input = event.currentTarget as HTMLInputElement;
		const next = input.files?.[0] ?? null;
		input.value = '';
		error = null;
		result = null;
		wrongFile = next !== null && addon !== null && !fileFitsAddon(addon, next.name);
		file = wrongFile ? null : next;
	}

	async function submit(event: SubmitEvent) {
		event.preventDefault();
		if (!addon || !file || busy) return;
		busy = true;
		error = null;
		result = null;
		try {
			const tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
			const value = await api.myData.importFile(addon, effectiveMode, file, tz);
			result = { addon, value };
			file = null;
			hasData = true;
		} catch (caught) {
			if (isCancelled(caught)) return;
			error = fileErrorText(addon, {
				code: caught instanceof ApiError ? caught.code : 'network',
				details: caught instanceof ApiError ? caught.details : undefined
			});
		} finally {
			busy = false;
		}
	}
</script>

<div class="mt-6" data-import-file>
	<h4 class="font-semibold">{m.my_data_addon_title()}</h4>
	<p class="mt-1 text-sm text-muted-foreground">{m.my_data_addon_text()}</p>
	{#if addon === null}
		<p class="mt-2 text-sm text-muted-foreground" data-no-addon>{m.my_data_addon_none()}</p>
	{:else}
		<form class="mt-3 flex max-w-md flex-col gap-3" onsubmit={submit} novalidate>
			<fieldset class="flex flex-wrap gap-4">
				<legend class="mb-1 text-sm font-semibold">{m.my_data_addon_choose()}</legend>
				{#each addons as id (id)}
					<label class="flex items-center gap-2 text-sm">
						<input
							type="radio"
							name="my-data-addon"
							value={id}
							checked={addon === id}
							onchange={() => select(id)}
						/>
						{addonName(id)}
					</label>
				{/each}
			</fieldset>
			<div class="flex flex-col items-start gap-2">
				<span class="text-sm font-semibold" id="my-data-file-label">
					{m.my_data_addon_file()}
				</span>
				<!-- The native field says its words in the browser's language: it stays hidden. -->
				<input
					bind:this={fileInput}
					type="file"
					accept={ADDON_FILES[addon].accept}
					class="sr-only"
					tabindex="-1"
					aria-hidden="true"
					onchange={chooseFile}
					data-addon-input
				/>
				<Button
					type="button"
					variant="secondary"
					aria-describedby="my-data-file-label"
					onclick={() => fileInput?.click()}
					data-addon-pick
				>
					{m.my_data_addon_pick()}
				</Button>
				{#if file}
					<p class="text-sm font-medium" data-addon-picked>
						{m.my_data_addon_picked({ name: file.name })}
					</p>
				{/if}
				{#if wrongFile}
					<p role="alert" class="text-sm text-destructive">
						{m.my_data_addon_wrong_file({ extension: ADDON_FILES[addon].extension })}
					</p>
				{/if}
			</div>
			{#if file && choices !== 'single'}
				<fieldset class="flex flex-col gap-2">
					<legend class="text-sm font-semibold">{m.my_data_mode_legend()}</legend>
					<label class="flex items-start gap-2 text-sm">
						<input
							type="radio"
							name="my-data-file-mode"
							value="merge"
							bind:group={mode}
							class="mt-1"
						/>
						<span>
							<span class="font-medium">{m.my_data_mode_merge()}</span>
							<span class="block text-muted-foreground">
								{m.my_data_mode_merge_help()}
							</span>
						</span>
					</label>
					<label class="flex items-start gap-2 text-sm">
						<input
							type="radio"
							name="my-data-file-mode"
							value="replace"
							bind:group={mode}
							class="mt-1"
						/>
						<span>
							<span class="font-medium">{m.my_data_mode_replace()}</span>
							<span class="block text-muted-foreground">
								{m.my_data_addon_replace_help()}
							</span>
						</span>
					</label>
				</fieldset>
			{/if}
			<div>
				<Button
					type="submit"
					variant={effectiveMode === 'replace' ? 'destructive' : 'primary'}
					disabled={!file || busy}
					loading={busy}
				>
					{choices === 'single'
						? m.my_data_import_button()
						: effectiveMode === 'replace'
							? m.my_data_replace_button()
							: m.my_data_merge_button()}
				</Button>
			</div>
		</form>
	{/if}
	{#if error}
		<p role="alert" class="mt-2 text-sm text-destructive" data-file-error>{error}</p>
	{/if}
	{#if result}
		<div
			class="mt-3 rounded-lg border border-border-strong bg-secondary/40 p-4"
			data-file-result
		>
			<h5 class="font-semibold">{m.my_data_report_title()} · {addonName(result.addon)}</h5>
			<p class="mt-1 text-sm">{resultCountsText(result.value)}</p>
			<ResultLists
				skipped={result.value.skipped}
				simplified={result.value.simplified}
				more={result.value.more}
			/>
		</div>
	{/if}
</div>
