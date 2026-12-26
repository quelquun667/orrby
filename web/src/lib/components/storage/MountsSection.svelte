<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import FolderIcon from '@lucide/svelte/icons/folder';
	import PencilIcon from '@lucide/svelte/icons/pencil';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import RefreshCwIcon from '@lucide/svelte/icons/refresh-cw';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import Undo2Icon from '@lucide/svelte/icons/undo-2';
	import UnplugIcon from '@lucide/svelte/icons/unplug';
	import type { AdminMount, Mount, User } from '#lib/api/types.ts';
	import MountDialog from '#lib/components/storage/MountDialog.svelte';
	import MountRemoveDialog from '#lib/components/storage/MountRemoveDialog.svelte';
	import MountStateBadge from '#lib/components/storage/MountStateBadge.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import {
		addCreate,
		clearAbout,
		createKey,
		effectiveMount,
		markRemove,
		markRescan,
		nameOfNew,
		removeCreate,
		removeKey,
		replaceCreate,
		rescanKey,
		setEdit,
		updateKey,
		validateEdit,
		validateNew,
		type NewMount,
		type NewMountErrors,
		type PendingMounts
	} from '#lib/forms/mounts-pending.ts';
	import { noticePending } from '#lib/forms/notice.ts';
	import { formatBytes, formatExactDate } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';
	import { skippedText, WATCH_TEXT, WATCH_TODO } from '#lib/storage/mounts.ts';

	/*
	 * The mounted spaces of Administration > Storage: the list with each
	 * space's state, what can be done to it, and what is pending (added,
	 * changed, to scan again, to remove). Nothing is sent from here: every
	 * action marks a change, and the page's "Save" bar applies them.
	 */
	let {
		mounts,
		folders,
		users,
		usersFailed = false,
		pending = $bindable(),
		errors
	}: {
		mounts: readonly AdminMount[];
		folders: readonly Mount[];
		users: readonly User[];
		usersFailed?: boolean;
		pending: PendingMounts;
		/** Why a step could not be applied, by step key: shown on the row. */
		errors: Record<string, string>;
	} = $props();

	const locale = getLocale();

	type Target =
		{ kind: 'add' } | { kind: 'new'; draft: NewMount } | { kind: 'stored'; mount: AdminMount };

	let dialogOpen = $state(false);
	let target = $state<Target>({ kind: 'add' });
	let removeOpen = $state(false);
	let removing = $state<AdminMount | null>(null);
	let counter = 0;

	const dialogMount = $derived(
		target.kind === 'stored' ? effectiveMount(target.mount, pending) : null
	);
	const dialogDraft = $derived(target.kind === 'new' ? target.draft : null);

	// A folder is taken when a space uses it (unless that space is to be removed) or another pending addition does.
	const dialogFolders = $derived(
		folders.map((folder): Mount => {
			const ownKey = target.kind === 'new' ? target.draft.key : '';
			const takenByPending = pending.creates.some(
				(created) => created.path === folder.path && created.key !== ownKey
			);
			const freed =
				folder.mountedSpaceId !== undefined && folder.mountedSpaceId in pending.removes;
			if (takenByPending) return { ...folder, mountedSpaceId: folder.mountedSpaceId ?? 0 };
			if (freed) return { ...folder, mountedSpaceId: undefined };
			return folder;
		})
	);

	function openAdd() {
		target = { kind: 'add' };
		dialogOpen = true;
	}

	function openEdit(mount: AdminMount) {
		target = { kind: 'stored', mount };
		dialogOpen = true;
	}

	function openEditNew(draft: NewMount) {
		target = { kind: 'new', draft };
		dialogOpen = true;
	}

	function check(value: { path: string; name: string }): NewMountErrors {
		if (target.kind === 'stored') {
			const code = validateEdit(target.mount, value.name, [...mounts], pending);
			return code ? { name: code } : {};
		}
		const key = target.kind === 'new' ? target.draft.key : '';
		return validateNew({ key, ...value }, mounts, folders, pending);
	}

	function submit(value: {
		path: string;
		name: string;
		readOnly: boolean;
		showHidden: boolean;
		access: NewMount['access'];
	}) {
		const before = JSON.stringify(pending);
		if (target.kind === 'stored') {
			pending = setEdit(pending, target.mount, {
				name: value.name,
				readOnly: value.readOnly,
				showHidden: value.showHidden,
				access: value.access
			});
		} else if (target.kind === 'new') {
			pending = replaceCreate(pending, { ...value, key: target.draft.key });
		} else {
			counter += 1;
			pending = addCreate(pending, { ...value, key: `new-${counter}` });
		}
		// Applying with nothing changed leaves no pending change: no Save bar, so nothing to announce.
		if (JSON.stringify(pending) === before) return;
		noticePending(target.kind === 'add' ? m.mount_added_pending() : m.mount_edited_pending());
	}

	function askRemove(mount: AdminMount) {
		removing = mount;
		removeOpen = true;
	}

	const accessText = (mount: AdminMount): string =>
		mount.access.length === 0
			? m.admin_mounts_access_admins()
			: m.admin_mounts_access_count({ count: mount.access.length });

	function lastScan(mount: AdminMount): string {
		const { finishedAt, startedAt } = mount.scan;
		const at = finishedAt ?? startedAt;
		return at ? formatExactDate(new Date(at), locale) : m.admin_mounts_never_scanned();
	}

	const hasContent = (mount: AdminMount) =>
		mount.scan.state !== 'pending' && (mount.scan.files > 0 || mount.scan.dirs > 0);
</script>

{#snippet flags(readOnly: boolean, showHidden: boolean)}
	<span class="inline-flex flex-wrap gap-x-3 gap-y-1 text-sm text-muted-foreground">
		<span>{readOnly ? m.admin_mounts_read_only() : m.admin_mounts_writable()}</span>
		<span>
			{showHidden ? m.admin_mounts_hidden_shown() : m.admin_mounts_hidden_not_shown()}
		</span>
	</span>
{/snippet}

{#snippet tag(text: string)}
	<span
		class="inline-flex items-center rounded-full border border-primary bg-primary-soft px-2.5 py-0.5 text-sm font-semibold whitespace-nowrap text-primary-ink"
	>
		{text}
	</span>
{/snippet}

{#snippet rowError(key: string)}
	{#if errors[key]}
		<p role="alert" class="mt-2 flex items-start gap-1.5 text-sm text-destructive">
			<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
			<span>{errors[key]}</span>
		</p>
	{/if}
{/snippet}

<section aria-labelledby="mounts-title" class="flex flex-col gap-3">
	<div class="flex flex-wrap items-start justify-between gap-3">
		<div class="min-w-0 flex-1 basis-64">
			<h3 id="mounts-title" class="text-lg font-semibold">{m.admin_mounts_title()}</h3>
			<p class="text-sm text-muted-foreground">{m.admin_mounts_intro()}</p>
		</div>
		<Button variant="secondary" onclick={openAdd}>
			<PlusIcon aria-hidden="true" />
			{m.admin_mounts_add()}
		</Button>
	</div>

	{#if mounts.length === 0 && pending.creates.length === 0}
		<div class="rounded-lg border border-dashed border-border-strong p-4">
			<p class="font-semibold">{m.admin_mounts_empty_title()}</p>
			<p class="mt-1 text-sm text-muted-foreground">{m.admin_mounts_empty_text()}</p>
		</div>
	{:else}
		<ul class="flex flex-col gap-3" aria-label={m.admin_mounts_list()}>
			{#each mounts as stored (stored.id)}
				{const mount = $derived(effectiveMount(stored, pending))}
				{const removed = $derived(stored.id in pending.removes)}
				{const changed = $derived(stored.id in pending.edits)}
				{const rescan = $derived(pending.rescans[stored.id])}
				{const watchTodo = $derived(WATCH_TODO[stored.scan.watch])}
				{const skipped = $derived(skippedText(stored.scan.skipped))}
				<li
					class={cn(
						'rounded-lg border p-4',
						removed ? 'border-destructive bg-destructive-soft' : 'border-border-strong',
						removed && 'opacity-90'
					)}
				>
					<div class="flex flex-wrap items-center gap-x-3 gap-y-1.5">
						<FolderIcon class="size-5 shrink-0 text-primary-ink" aria-hidden="true" />
						<h4
							class={cn('min-w-0 text-base font-semibold', removed && 'line-through')}
						>
							{mount.name}
						</h4>
						<MountStateBadge state={stored.scan.state} />
						{#if removed}{@render tag(m.admin_mounts_tag_remove())}{/if}
						{#if changed}{@render tag(m.admin_mounts_tag_edit())}{/if}
						{#if rescan}{@render tag(m.admin_mounts_tag_rescan())}{/if}
					</div>
					<p class="mt-1 font-mono text-sm break-all text-muted-foreground">
						{stored.path}
					</p>
					<div class="mt-1">{@render flags(mount.readOnly, mount.showHidden)}</div>

					<dl
						class="mt-3 grid grid-cols-1 gap-x-6 gap-y-1.5 text-sm sm:grid-cols-[auto_1fr]"
					>
						{#if hasContent(stored)}
							<dt class="text-muted-foreground">{m.admin_mounts_size()}</dt>
							<dd>
								{m.admin_mounts_size_value({
									files: m.mount_files({ count: stored.scan.files }),
									dirs: m.mount_dirs({ count: stored.scan.dirs }),
									size: formatBytes(stored.scan.bytes, locale)
								})}
							</dd>
						{/if}
						<dt class="text-muted-foreground">{m.admin_mounts_last_scan()}</dt>
						<dd>{lastScan(stored)}</dd>
						<dt class="text-muted-foreground">{m.admin_mounts_watch()}</dt>
						<dd>
							{WATCH_TEXT[stored.scan.watch]()}
							{#if watchTodo}
								<span class="mt-0.5 block text-muted-foreground">
									{watchTodo()}
								</span>
							{/if}
						</dd>
						{#if skipped}
							<dt class="text-muted-foreground">{m.admin_mounts_skipped()}</dt>
							<dd>{skipped}</dd>
						{/if}
						<dt class="text-muted-foreground">{m.admin_mounts_access()}</dt>
						<dd>{accessText(mount)}</dd>
					</dl>

					{#if stored.scan.offline?.length}
						<p class="mt-3 text-sm text-muted-foreground">
							{m.admin_mounts_offline_subfolders({
								folders: stored.scan.offline.join(', ')
							})}
						</p>
					{/if}
					{#if stored.scan.state === 'offline'}
						<div
							role="alert"
							class="mt-3 flex gap-3 rounded-lg border border-destructive bg-destructive-soft p-3"
						>
							<UnplugIcon
								class="mt-0.5 size-5 shrink-0 text-destructive"
								aria-hidden="true"
							/>
							<div class="min-w-0">
								<p class="font-semibold">{m.admin_mounts_offline_title()}</p>
								<p class="mt-0.5 text-sm">{m.admin_mounts_offline_text()}</p>
							</div>
						</div>
					{:else if stored.scan.state === 'suspect_empty'}
						<div
							role="alert"
							class="mt-3 flex gap-3 rounded-lg border border-warning bg-warning-soft p-3"
						>
							<TriangleAlertIcon
								class="mt-0.5 size-5 shrink-0 text-warning"
								aria-hidden="true"
							/>
							<div class="min-w-0">
								<p class="font-semibold">{m.admin_mounts_empty_state_title()}</p>
								{#if stored.scan.error === 'replaced'}
									<p class="mt-0.5 text-sm">{m.admin_mounts_replaced_text()}</p>
								{/if}
								<p class="mt-0.5 text-sm">{m.admin_mounts_empty_state_text()}</p>
								<Button
									variant="secondary"
									size="sm"
									class="mt-2 max-md:h-11"
									disabled={removed || rescan?.confirmEmpty === true}
									aria-label={m.admin_mounts_empty_confirm_for({
										name: mount.name
									})}
									onclick={() => (pending = markRescan(pending, stored.id, true))}
								>
									{m.admin_mounts_empty_confirm()}
								</Button>
							</div>
						</div>
					{:else if stored.scan.state === 'error'}
						<div
							role="alert"
							class="mt-3 flex gap-3 rounded-lg border border-destructive bg-destructive-soft p-3"
						>
							<CircleAlertIcon
								class="mt-0.5 size-5 shrink-0 text-destructive"
								aria-hidden="true"
							/>
							<div class="min-w-0">
								<p class="font-semibold">{m.admin_mounts_error_title()}</p>
								<p class="mt-0.5 text-sm">{m.admin_mounts_error_text()}</p>
							</div>
						</div>
					{/if}

					{#if removed || changed || rescan}
						<p class="mt-3 text-sm text-muted-foreground">
							{m.admin_mounts_pending_hint()}
						</p>
					{/if}
					{@render rowError(updateKey(stored.id))}
					{@render rowError(rescanKey(stored.id))}
					{@render rowError(removeKey(stored.id))}

					<div class="mt-3 flex flex-wrap gap-2">
						<Button
							variant="secondary"
							size="sm"
							class="max-md:h-11"
							disabled={removed}
							aria-label={m.admin_mounts_edit_for({ name: mount.name })}
							onclick={() => openEdit(stored)}
						>
							<PencilIcon aria-hidden="true" />
							{m.admin_mounts_edit()}
						</Button>
						<Button
							variant="secondary"
							size="sm"
							class="max-md:h-11"
							disabled={removed ||
								rescan !== undefined ||
								stored.scan.state === 'scanning'}
							aria-label={m.admin_mounts_rescan_for({ name: mount.name })}
							onclick={() => (pending = markRescan(pending, stored.id, false))}
						>
							<RefreshCwIcon aria-hidden="true" />
							{m.admin_mounts_rescan()}
						</Button>
						<Button
							variant="secondary"
							size="sm"
							class="text-destructive max-md:h-11"
							disabled={removed}
							aria-label={m.admin_mounts_remove_for({ name: mount.name })}
							onclick={() => askRemove(stored)}
						>
							<Trash2Icon aria-hidden="true" />
							{m.admin_mounts_remove()}
						</Button>
						{#if removed || changed || rescan}
							<Button
								variant="ghost"
								size="sm"
								class="max-md:h-11"
								aria-label={m.admin_mounts_undo_for({ name: mount.name })}
								onclick={() => (pending = clearAbout(pending, stored.id))}
							>
								<Undo2Icon aria-hidden="true" />
								{m.admin_mounts_undo()}
							</Button>
						{/if}
					</div>
				</li>
			{/each}

			{#each pending.creates as created (created.key)}
				<li class="rounded-lg border border-primary bg-primary-soft p-4">
					<div class="flex flex-wrap items-center gap-x-3 gap-y-1.5">
						<FolderIcon class="size-5 shrink-0 text-primary-ink" aria-hidden="true" />
						<h4 class="min-w-0 text-base font-semibold">{nameOfNew(created)}</h4>
						{@render tag(m.admin_mounts_tag_new())}
					</div>
					<p class="mt-1 font-mono text-sm break-all text-muted-foreground">
						{created.path}
					</p>
					<div class="mt-1">{@render flags(created.readOnly, created.showHidden)}</div>
					<p class="mt-2 text-sm">
						{created.access.length === 0
							? m.admin_mounts_access_admins()
							: m.admin_mounts_access_count({ count: created.access.length })}
					</p>
					<p class="mt-1 text-sm text-muted-foreground">
						{m.admin_mounts_pending_hint()}
					</p>
					{@render rowError(createKey(created.key))}
					<div class="mt-3 flex flex-wrap gap-2">
						<Button
							variant="secondary"
							size="sm"
							class="max-md:h-11"
							aria-label={m.admin_mounts_edit_for({ name: nameOfNew(created) })}
							onclick={() => openEditNew(created)}
						>
							<PencilIcon aria-hidden="true" />
							{m.admin_mounts_edit()}
						</Button>
						<Button
							variant="ghost"
							size="sm"
							class="max-md:h-11"
							aria-label={m.admin_mounts_undo_for({ name: nameOfNew(created) })}
							onclick={() => (pending = removeCreate(pending, created.key))}
						>
							<Undo2Icon aria-hidden="true" />
							{m.admin_mounts_undo()}
						</Button>
					</div>
				</li>
			{/each}
		</ul>
	{/if}
</section>

<MountDialog
	bind:open={dialogOpen}
	folders={dialogFolders}
	{users}
	{usersFailed}
	mount={dialogMount}
	draft={dialogDraft}
	{check}
	onsubmit={submit}
/>

{#if removing}
	<MountRemoveDialog
		bind:open={removeOpen}
		name={effectiveMount(removing, pending).name}
		onconfirm={(typed) => {
			if (removing) pending = markRemove(pending, removing.id, typed);
		}}
	/>
{/if}
