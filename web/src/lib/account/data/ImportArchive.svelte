<script lang="ts">
	import { api, ApiError } from '#lib/api/index.ts';
	import { isCancelled } from '#lib/api/client.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { activity } from '#lib/tasks/activity.svelte.ts';
	import { uploads } from '#lib/upload/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import PickFileDialog from './PickFileDialog.svelte';
	import { archiveIsProtected, isArchiveName } from './rules.ts';
	import { archiveErrorText } from './text.ts';
	import type { ImportMode } from './types.ts';

	/*
	 * Import an archive of "All my data": the file comes from the device (sent
	 * to the personal space by the usual upload, resumable and counted in the
	 * quota) or is already in the personal space. Then "Merge" or "Replace"
	 * (which asks for the password and the code, as everywhere), and the
	 * passphrase when the archive ends with `.age` or the server asks for it.
	 * The task goes on in the Activity panel; its summary comes back here.
	 */
	let chosen = $state<{ id: string; name: string } | null>(null);
	let sending = $state<{ id: string; name: string } | null>(null);
	let sendError = $state(false);
	let mode = $state<ImportMode>('merge');
	let passphrase = $state('');
	let needsPassphrase = $state(false);
	let busy = $state(false);
	let error = $state<{ text: string; passphrase: boolean } | null>(null);
	let started = $state(false);
	let pickOpen = $state(false);
	let fileInput = $state<HTMLInputElement | null>(null);

	const askPassphrase = $derived(
		needsPassphrase || (chosen !== null && archiveIsProtected(chosen.name))
	);
	const upload = $derived(sending ? uploads.tasks.find((t) => t.id === sending!.id) : undefined);
	const percent = $derived(
		upload && upload.size > 0
			? Math.min(100, Math.floor((upload.loaded / upload.size) * 100))
			: 0
	);
	const ready = $derived(
		chosen !== null && !busy && sending === null && (!askPassphrase || passphrase !== '')
	);

	function choose(node: { id: string; name: string }) {
		chosen = node;
		error = null;
		started = false;
		needsPassphrase = false;
	}

	async function fromDevice(event: Event) {
		const input = event.currentTarget as HTMLInputElement;
		const file = input.files?.[0];
		input.value = '';
		if (!file) return;
		error = null;
		sendError = false;
		started = false;
		if (!isArchiveName(file.name)) {
			error = { text: m.my_data_not_archive(), passphrase: false };
			return;
		}
		try {
			const space = (await api.listSpaces()).spaces.find((s) => s.kind === 'personal');
			if (!space) throw new Error('no personal space');
			const [id] = uploads.enqueue([{ file, relativePath: file.name }], {
				spaceId: space.id,
				parentId: null
			});
			sending = { id, name: file.name };
			chosen = null;
		} catch {
			sendError = true;
		}
	}

	// Once the upload is done, the file is found in the root of the personal space by its final name.
	$effect(() => {
		const task = upload;
		if (!task || !sending) return;
		if (task.status === 'failed' || task.status === 'cancelled') {
			sending = null;
			sendError = true;
		} else if (task.status === 'done') {
			const wanted = task.finalName ?? task.name;
			sending = null;
			void api
				.listSpaces()
				.then(async (spaces) => {
					const space = spaces.spaces.find((s) => s.kind === 'personal');
					if (!space) throw new Error('no personal space');
					const root = await api.listRoot(space.id);
					const node = root.children.find(
						(c) => 'isDir' in c && !c.isDir && c.name === wanted
					);
					if (!node) throw new Error('not found');
					choose({ id: node.id, name: node.name });
				})
				.catch(() => (sendError = true));
		}
	});

	async function start(event: SubmitEvent) {
		event.preventDefault();
		if (!chosen || !ready) return;
		busy = true;
		error = null;
		try {
			await api.myData.importArchive({
				node: chosen.id,
				mode,
				...(askPassphrase ? { passphrase } : {})
			});
			started = true;
			chosen = null;
			passphrase = '';
			needsPassphrase = false;
			activity.announce();
		} catch (caught) {
			if (isCancelled(caught)) return;
			const code = caught instanceof ApiError ? caught.code : 'network';
			if (code === 'passphrase_required') needsPassphrase = true;
			error = {
				text: archiveErrorText({
					code,
					details: caught instanceof ApiError ? caught.details : undefined
				}),
				passphrase: code === 'passphrase_required' || code === 'passphrase_wrong'
			};
		} finally {
			busy = false;
		}
	}
</script>

<div class="mt-4" data-import-archive>
	<h4 class="font-semibold">{m.my_data_archive_title()}</h4>
	<p class="mt-1 text-sm text-muted-foreground">{m.my_data_archive_text()}</p>
	<div class="mt-3 flex flex-wrap gap-2">
		<input
			bind:this={fileInput}
			type="file"
			accept=".zip,.age,application/zip"
			class="sr-only"
			tabindex="-1"
			aria-hidden="true"
			onchange={fromDevice}
			data-archive-input
		/>
		<Button type="button" variant="secondary" onclick={() => fileInput?.click()}>
			{m.my_data_pick_device()}
		</Button>
		<Button type="button" variant="secondary" onclick={() => (pickOpen = true)}>
			{m.my_data_pick_space()}
		</Button>
	</div>
	{#if sending}
		<p role="status" class="mt-2 text-sm text-muted-foreground" data-sending>
			{m.my_data_uploading({ percent })}
		</p>
	{/if}
	{#if sendError}
		<p role="alert" class="mt-2 text-sm text-destructive">{m.my_data_upload_failed()}</p>
	{/if}
	{#if chosen}
		<form class="mt-3 flex max-w-md flex-col gap-3" onsubmit={start} novalidate>
			<p class="text-sm font-medium" data-picked>{m.my_data_picked({ name: chosen.name })}</p>
			<fieldset class="flex flex-col gap-2">
				<legend class="text-sm font-semibold">{m.my_data_mode_legend()}</legend>
				<label class="flex items-start gap-2 text-sm">
					<input
						type="radio"
						name="my-data-mode"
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
						name="my-data-mode"
						value="replace"
						bind:group={mode}
						class="mt-1"
					/>
					<span>
						<span class="font-medium">{m.my_data_mode_replace()}</span>
						<span class="block text-muted-foreground">
							{m.my_data_mode_replace_help()}
						</span>
					</span>
				</label>
			</fieldset>
			{#if askPassphrase}
				<Field
					id="my-data-import-passphrase"
					label={m.my_data_import_passphrase()}
					bind:value={passphrase}
					password
					autocomplete="off"
					error={error?.passphrase ? error.text : null}
				/>
			{/if}
			<div>
				<Button
					type="submit"
					variant={mode === 'replace' ? 'destructive' : 'primary'}
					disabled={!ready}
					loading={busy}
				>
					{mode === 'replace' ? m.my_data_replace_button() : m.my_data_merge_button()}
				</Button>
			</div>
		</form>
	{/if}
	{#if error && !error.passphrase}
		<p role="alert" class="mt-2 text-sm text-destructive" data-import-error>{error.text}</p>
	{/if}
	{#if started}
		<p role="status" class="mt-2 text-sm text-success" data-import-started>
			{m.my_data_import_started()}
		</p>
	{/if}
</div>

<PickFileDialog bind:open={pickOpen} onpick={choose} />
