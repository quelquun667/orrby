<script lang="ts">
	import { onMount, tick } from 'svelte';
	import { api, type Space } from '#lib/api/index.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import {
		applyImport,
		ImportError,
		previewImport,
		type ImportLevel,
		type ImportPreview,
		type ManualReason,
		type RefusalCode,
		type UnknownReason,
		type WarningCode
	} from './client.ts';

	/*
	 * The import of Windows rights, under its card on Administration >
	 * Components (loaded on demand). Nothing here is a setting: the page's
	 * "Save" bar has nothing to send, so the props of a settings form are
	 * taken and left alone. Send the script's file, pick a mounted or team
	 * space, read the preview folder by folder, then "Apply" with a
	 * confirmation that sums up the folders and entries. Applying sends the
	 * same file and the preview's fingerprint: the server answers 409 when
	 * the rights changed since (preview again).
	 */
	// The settings-form props the Components page passes (addonId,
	// onchange, refusal, generation) stay unread: nothing here is saved by
	// its bar.
	// eslint-disable-next-line svelte/no-unused-props
	let {
		fetchFn = fetch,
		disabled = false
	}: {
		addonId?: string;
		onchange?: (change: null) => void;
		refusal?: unknown;
		generation?: number;
		/** A save of the page is running: nothing is sent meanwhile. */
		disabled?: boolean;
		fetchFn?: typeof fetch;
	} = $props();

	let spaces = $state.raw<Space[]>([]);
	let spaceId = $state('');
	let file = $state.raw<File | null>(null);
	let preview = $state.raw<ImportPreview | null>(null);
	// The box "Replace also the rights of the space root", off by default.
	let replaceRoot = $state(false);
	let busy = $state(false);
	let confirming = $state(false);
	let message = $state<string | null>(null);
	let confirmButton = $state<HTMLButtonElement | null>(null);
	let applyButton = $state<HTMLButtonElement | null>(null);

	onMount(async () => {
		try {
			spaces = (await api.listSpaces()).spaces.filter((s) => s.kind !== 'personal');
		} catch {
			spaces = [];
		}
	});

	// The rights window's words (PermissionsDialog), so a level has one name.
	const levels: Record<ImportLevel, () => string> = {
		drop: m.access_level_drop,
		read: m.access_level_read,
		write: m.access_level_write,
		full: m.access_level_full
	};
	const warnings: Record<WarningCode, () => string> = {
		deny: m.ntfsimport_warn_deny,
		deny_inherited: m.ntfsimport_warn_deny_inherited,
		scope: m.ntfsimport_warn_scope,
		system_sid: m.ntfsimport_warn_system_sid,
		unknown_sid: m.ntfsimport_warn_unknown_sid,
		narrow_rights: m.ntfsimport_warn_narrow_rights,
		no_delete: m.ntfsimport_warn_no_delete,
		invalid_rule: m.ntfsimport_warn_invalid_rule,
		deny_group: m.ntfsimport_warn_deny_group,
		inactive_account: m.ntfsimport_warn_inactive_account
	};
	const refusals: Record<RefusalCode, () => string> = {
		export_errors: m.ntfsimport_refusal_export_errors,
		export_incomplete: m.ntfsimport_refusal_export_incomplete
	};
	const manualReasons: Record<ManualReason, () => string> = {
		deny_group: m.ntfsimport_manual_deny_group,
		deny_unknown: m.ntfsimport_manual_deny_unknown,
		deny_via_group: m.ntfsimport_manual_deny_via_group,
		invalid_rule: m.ntfsimport_manual_invalid_rule
	};
	const unknownReasons: Record<UnknownReason, () => string> = {
		unknown: m.ntfsimport_unknown_reason_unknown,
		local: m.ntfsimport_unknown_reason_local,
		disabled: m.ntfsimport_unknown_reason_disabled,
		missing: m.ntfsimport_unknown_reason_missing
	};

	function failure(error: unknown): string {
		if (error instanceof ImportError) {
			if (error.status === 409) return m.ntfsimport_changed();
			if (error.status === 413) return m.ntfsimport_too_large();
			return m.ntfsimport_error({ message: error.message || String(error.status) });
		}
		return m.ntfsimport_error({ message: String(error) });
	}

	function picked(event: Event) {
		file = (event.currentTarget as HTMLInputElement).files?.[0] ?? null;
		preview = null;
		replaceRoot = false;
		confirming = false;
		message = null;
	}

	async function runPreview() {
		if (!file || !spaceId) return;
		busy = true;
		message = null;
		confirming = false;
		try {
			preview = await previewImport(Number(spaceId), file, fetchFn, replaceRoot);
		} catch (error) {
			preview = null;
			message = failure(error);
		} finally {
			busy = false;
		}
	}

	async function askApply() {
		confirming = true;
		await tick();
		confirmButton?.focus();
	}

	async function cancelApply() {
		confirming = false;
		await tick();
		applyButton?.focus();
	}

	async function runApply() {
		if (!file || !preview) return;
		busy = true;
		try {
			const done = await applyImport(
				Number(spaceId),
				preview.fingerprint,
				file,
				fetchFn,
				replaceRoot
			);
			message = m.ntfsimport_done({ folders: done.folderCount, entries: done.entryCount });
			preview = null;
		} catch (error) {
			message = failure(error);
			if (error instanceof ImportError && error.status === 409) preview = null;
		} finally {
			busy = false;
			confirming = false;
		}
	}
</script>

<section class="flex flex-col gap-4" data-testid="ntfsimport">
	<p class="text-sm text-muted-foreground">{m.ntfsimport_intro()}</p>
	<div class="flex flex-col gap-3 sm:flex-row sm:items-end">
		<label class="flex flex-col gap-1 text-sm">
			<span>{m.ntfsimport_file()}</span>
			<input
				id="ntfsimport-file"
				type="file"
				accept=".json,application/json"
				onchange={picked}
			/>
		</label>
		<label class="flex flex-col gap-1 text-sm">
			<span>{m.ntfsimport_space()}</span>
			{#if spaces.length === 0}
				<span class="text-muted-foreground">{m.ntfsimport_no_space()}</span>
			{:else}
				<select
					id="ntfsimport-space"
					class="h-9 rounded-md border border-input bg-background px-2"
					bind:value={spaceId}
					onchange={() => {
						preview = null;
						confirming = false;
						replaceRoot = false;
					}}
				>
					<option value="" disabled>{m.ntfsimport_space_pick()}</option>
					{#each spaces as space (space.id)}
						<option value={String(space.id)}>{space.name}</option>
					{/each}
				</select>
			{/if}
		</label>
		<Button type="button" disabled={disabled || busy || !file || !spaceId} onclick={runPreview}>
			{m.ntfsimport_preview()}
		</Button>
	</div>

	{#if message}
		<p role="status" class="text-sm" id="ntfsimport-message">{message}</p>
	{/if}

	{#if preview}
		<p class="text-sm font-medium" id="ntfsimport-summary">
			{m.ntfsimport_summary({ folders: preview.folderCount, entries: preview.entryCount })}
		</p>
		{#if preview.blocked}
			<div
				role="alert"
				id="ntfsimport-blocked"
				class="rounded-md border border-destructive p-3 text-sm"
			>
				<p class="font-medium">{m.ntfsimport_blocked_title()}</p>
				<ul class="list-disc ps-5">
					{#each preview.refusals as code (code)}
						<li data-refusal={code}>{refusals[code]?.() ?? code}</li>
					{/each}
					{#if preview.rootManual}
						<li data-refusal="root_manual">{m.ntfsimport_blocked_root()}</li>
					{/if}
					{#each preview.conflicts as paths, i (i)}
						<li class="break-all" data-conflict>
							{m.ntfsimport_blocked_conflict({ paths: paths.join(' · ') })}
						</li>
					{/each}
				</ul>
			</div>
		{/if}
		{#if preview.rootEmpty}
			<p class="text-amber-700 dark:text-amber-400 text-sm" id="ntfsimport-root-empty">
				{m.ntfsimport_root_empty()}
			</p>
		{/if}
		{#if preview.manual.length > 0}
			<div>
				<h3 class="text-sm font-medium">{m.ntfsimport_manual_title()}</h3>
				<p class="text-xs text-muted-foreground">{m.ntfsimport_manual_hint()}</p>
				<ul class="text-sm" id="ntfsimport-manual">
					{#each preview.manual as f (f.path)}<li
							class="break-all"
							data-reason={f.reason}
						>
							{f.path === '' ? '/' : f.path} : {manualReasons[f.reason]?.() ??
								f.reason}
						</li>{/each}
				</ul>
			</div>
		{/if}
		{#if preview.folders.some((f) => f.path === '' && f.found)}
			<label class="flex items-start gap-2 text-sm">
				<input
					id="ntfsimport-replace-root"
					type="checkbox"
					class="mt-0.5 size-5 shrink-0 cursor-pointer accent-primary disabled:cursor-not-allowed"
					checked={replaceRoot}
					disabled={disabled || busy}
					onchange={(event) => {
						replaceRoot = event.currentTarget.checked;
						void runPreview();
					}}
				/>
				<span>
					{m.ntfsimport_replace_root()}
					<span class="block text-xs text-muted-foreground">
						{m.ntfsimport_replace_root_hint()}
					</span>
				</span>
			</label>
		{/if}
		<ul class="flex flex-col gap-3" aria-label={m.ntfsimport_preview()}>
			{#each preview.folders as folder (folder.path)}
				<!-- A locked folder (a Deny the import cannot write) has no entry
				     and no inheritance, whatever the folder did under Windows. -->
				{const locked = $derived(
					folder.found && preview.manual.some((f) => f.path === folder.path)
				)}
				<li class="rounded-md border p-3 text-sm" data-path={folder.path}>
					<p class="font-medium break-all">
						{folder.path === '' ? '/' : folder.path}
						{#if locked}<span class="ms-2 text-xs text-destructive" data-locked>
								{m.ntfsimport_locked()}
							</span>{/if}
						{#if folder.cutInheritance || locked}<span class="ms-2 text-xs">
								{m.ntfsimport_cut()}
							</span>{/if}
						{#if !folder.found}<span class="ms-2 text-xs text-destructive">
								{m.ntfsimport_missing()}
							</span>{/if}
						{#if folder.kept}<span class="ms-2 text-xs text-muted-foreground" data-kept>
								{m.ntfsimport_root_kept()}
							</span>{/if}
					</p>
					{#if locked}
						<p class="text-muted-foreground" data-locked-hint>
							{m.ntfsimport_locked_hint()}
						</p>
					{:else if folder.entries.length === 0}
						<p class="text-muted-foreground">{m.ntfsimport_no_entry()}</p>
					{:else}
						<ul>
							{#each folder.entries as entry (entry.kind + entry.id)}
								<li data-entry>{entry.name} · {levels[entry.level]()}</li>
							{/each}
						</ul>
					{/if}
					{#each folder.warnings as warning, i (i)}
						<p class="text-amber-700 dark:text-amber-400" data-warning={warning.code}>
							{warnings[warning.code]?.() ?? warning.code} : {warning.name ||
								warning.sid}
						</p>
					{/each}
				</li>
			{/each}
		</ul>
		{#if preview.missing.length > 0}
			<div>
				<h3 class="text-sm font-medium">{m.ntfsimport_missing_title()}</h3>
				<ul class="text-sm" id="ntfsimport-missing">
					{#each preview.missing as path (path)}<li class="break-all">{path}</li>{/each}
				</ul>
			</div>
		{/if}
		{#if preview.unknown.length > 0}
			<div>
				<h3 class="text-sm font-medium">{m.ntfsimport_unknown_title()}</h3>
				<ul class="text-sm" id="ntfsimport-unknown">
					{#each preview.unknown as u (u.sid)}<li
							class="break-all"
							data-reason={u.reason}
						>
							{u.name} ({u.sid}){u.reason && unknownReasons[u.reason]
								? ` · ${unknownReasons[u.reason]()}`
								: ''}
						</li>{/each}
				</ul>
			</div>
		{/if}
		{#if preview.errors.length > 0}
			<div>
				<h3 class="text-sm font-medium">{m.ntfsimport_errors_title()}</h3>
				<ul class="text-sm">
					{#each preview.errors as e, i (i)}<li class="break-all">
							{e.Path} : {e.Message}
						</li>{/each}
				</ul>
			</div>
		{/if}
		{#if confirming}
			<div
				role="alertdialog"
				aria-labelledby="ntfsimport-confirm"
				class="rounded-md border p-3"
			>
				<p id="ntfsimport-confirm" class="text-sm">
					{m.ntfsimport_confirm({
						folders: preview.folderCount,
						entries: preview.entryCount
					})}
				</p>
				<div class="mt-2 flex gap-2">
					<Button type="button" variant="secondary" disabled={busy} onclick={cancelApply}>
						{m.ntfsimport_cancel()}
					</Button>
					<Button
						type="button"
						disabled={busy}
						onclick={runApply}
						bind:ref={confirmButton}
					>
						{m.ntfsimport_confirm_yes()}
					</Button>
				</div>
			</div>
		{:else}
			<div>
				<Button
					type="button"
					disabled={disabled || busy || preview.folderCount === 0 || preview.blocked}
					onclick={askApply}
					bind:ref={applyButton}
				>
					{m.ntfsimport_apply()}
				</Button>
			</div>
		{/if}
	{/if}
</section>
