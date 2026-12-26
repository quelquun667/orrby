<script lang="ts">
	import FolderIcon from '@lucide/svelte/icons/folder';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import XIcon from '@lucide/svelte/icons/x';
	import { toast } from 'svelte-sonner';
	import { api, ApiError } from '#lib/api/index.ts';
	import type { AccessLevel, Group, TeamSpace, User } from '#lib/api/types.ts';
	import {
		orderSteps,
		sameName,
		NO_QUOTA,
		spaceDraftOf,
		spaceStep,
		withEntry,
		type SpaceDraft,
		type SpaceStep
	} from '#lib/admin/teams-pending.ts';
	import { quotaDraftOf } from '#lib/admin/quotas.ts';
	import QuotaFields from '#lib/components/admin/QuotaFields.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { spaces as sidebarSpaces } from '#lib/files/spaces.svelte.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import SaveBar from '#lib/forms/SaveBar.svelte';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';

	/*
	 * Administration > Team spaces (#272): one space per department, its
	 * name and who reaches its root (people and groups). Deleting asks for
	 * the name typed again and is soft: the space can be restored for 30
	 * days. Every change waits for "Save" (owner's decision, 2026-11-15).
	 * Its quota (#274) is set here too, behind "Save" like the rest.
	 */
	let users = $state<User[]>([]);
	let groups = $state<Group[]>([]);
	let rows = $state<TeamSpace[]>([]);
	let saved = $state<SpaceDraft[]>([]);
	let drafts = $state<SpaceDraft[]>([]);
	let status = $state<'loading' | 'ready' | 'error'>('loading');
	let failures = $state<Record<string, string>>({});
	let fresh = 0;

	async function load() {
		status = 'loading';
		try {
			const [list, people, teams] = await Promise.all([
				api.teams.groups.listTeamSpaces(),
				api.listUsers(),
				api.teams.groups.listGroups()
			]);
			rows = list.spaces;
			users = people.users;
			groups = teams.groups;
			saved = list.spaces.map((x) => spaceDraftOf(x, getLocale()));
			drafts = list.spaces.map((x) => spaceDraftOf(x, getLocale()));
			status = 'ready';
		} catch {
			status = 'error';
		}
	}
	$effect(() => {
		void load();
	});

	const savedOf = (key: string) => saved.find((s) => s.key === key);
	const rowOf = (id: number | null) => rows.find((r) => r.id === id);
	const steps = $derived(orderSteps<SpaceStep>(drafts.map((d) => spaceStep(savedOf(d.key), d))));
	const changed = (d: SpaceDraft) => steps.some((s) => s.key === d.key);
	const live = $derived(drafts.filter((d) => !d.deleted));
	const deleted = $derived(drafts.filter((d) => d.deleted));

	const LEVELS: { value: AccessLevel; label: () => string }[] = [
		{ value: 'full', label: m.spaces_level_full },
		{ value: 'write', label: m.spaces_level_write },
		{ value: 'read', label: m.spaces_level_read },
		{ value: 'drop', label: m.spaces_level_drop }
	];

	const principalName = (kind: 'user' | 'group', id: number) =>
		kind === 'user'
			? (users.find((u) => u.id === id)?.username ?? '?')
			: (groups.find((g) => g.id === id)?.name ?? '?');

	function messageOf(error: unknown): string {
		if (error instanceof ApiError) {
			const code = error.fields?.name;
			if (code === 'taken') return m.spaces_error_taken();
			if (code === 'required') return m.groups_error_required();
			if (code === 'too_long') return m.groups_error_too_long();
			if (code) return m.spaces_error_invalid();
			if (error.fields?.access) return m.spaces_error_access();
			if (Object.keys(error.fields ?? {}).some((k) => k.startsWith('quota')))
				return m.quotas_bytes_invalid();
			if (error.code === 'space_confirm_mismatch') return m.spaces_error_confirm();
			if (error.code === 'space_name_taken') return m.spaces_error_restore_taken();
		}
		return m.groups_error_failed();
	}

	async function save(): Promise<boolean> {
		const next: Record<string, string> = {};
		let done = 0;
		for (const step of steps) {
			try {
				const g = api.teams.groups;
				if (step.kind === 'create') await g.createTeamSpace(step.request);
				else if (step.kind === 'update') await g.updateTeamSpace(step.id, step.request);
				else if (step.kind === 'delete')
					await g.deleteTeamSpace(step.id, { confirmName: step.confirmName });
				else await g.restoreTeamSpace(step.id);
				done++;
			} catch (error) {
				next[step.key] = messageOf(error);
			}
		}
		const failedDrafts = drafts.filter((d) => next[d.key]);
		await load();
		for (const d of failedDrafts) {
			const i = drafts.findIndex((x) => x.key === d.key);
			if (i >= 0) drafts[i] = d;
			else drafts.push(d);
		}
		failures = next;
		// The sidebar shows the team spaces one reaches: it reads them again.
		void sidebarSpaces.refresh().catch(() => {});
		if (Object.keys(next).length === 0) toast.success(m.admin_save_done());
		else toast.error(m.admin_save_partial({ done, failed: Object.keys(next).length }));
		// A refused change may leave nothing pending (a group that could not be deleted is read again): the person still sees why.
		return Object.keys(next).length === 0;
	}

	function discard() {
		drafts = saved.map((s) => ({ ...s, access: s.access.map((e) => ({ ...e })) }));
		failures = {};
	}

	$effect(() =>
		pending.register({
			get count() {
				return steps.length;
			},
			save,
			discard
		})
	);

	function addSpace() {
		fresh++;
		drafts.push({
			key: `new${fresh}`,
			id: null,
			name: '',
			access: [],
			quota: NO_QUOTA,
			quotaDraft: quotaDraftOf(NO_QUOTA),
			remove: false,
			confirmName: '',
			deleted: false,
			restore: false
		});
		queueMicrotask(() => document.getElementById(`space-name-new${fresh}`)?.focus());
	}

	// What the "Add" row of each space has chosen: "user:3" or "group:1", and a level.
	let picks = $state<Record<string, { who: string; level: AccessLevel }>>({});
	// Read in the template: it must not write the state (state_unsafe_mutation).
	const pickOf = (key: string) => picks[key] ?? { who: '', level: 'read' as AccessLevel };
	const setPick = (key: string, change: Partial<{ who: string; level: AccessLevel }>) =>
		(picks[key] = { ...pickOf(key), ...change });
	// Said when the person or group added already had an entry (its level changed).
	let notices = $state<Record<string, string>>({});
	function addEntry(d: SpaceDraft) {
		const pick = pickOf(d.key);
		const [kind, id] = pick.who.split(':');
		if (!id) return;
		const there = d.access.some(
			(e) => e.principal.kind === kind && e.principal.id === Number(id)
		);
		notices[d.key] = there
			? m.spaces_entry_exists({
					name: principalName(kind as 'user' | 'group', Number(id)),
					level: LEVELS.find((l) => l.value === pick.level)?.label() ?? ''
				})
			: '';
		d.access = withEntry(
			d.access,
			{ kind: kind as 'user' | 'group', id: Number(id) },
			pick.level
		);
		setPick(d.key, { who: '' });
	}

	// The delete dialog: the name typed again.
	let deleting = $state<SpaceDraft | null>(null);
	let typed = $state('');
	let deleteOpen = $state(false);
	// The server's comparison (EqualFold after trimming, teamConfirmMatches).
	const matches = $derived(!!deleting && typed.trim() !== '' && sameName(typed, deleting.name));
	function askDelete(d: SpaceDraft) {
		if (d.id === null) {
			drafts = drafts.filter((x) => x.key !== d.key);
			return;
		}
		if (d.remove) {
			d.remove = false;
			d.confirmName = '';
			return;
		}
		deleting = d;
		typed = '';
		deleteOpen = true;
	}
	function confirmDelete(event: Event) {
		event.preventDefault();
		if (!deleting || !matches) return;
		deleting.remove = true;
		deleting.confirmName = typed;
		deleteOpen = false;
	}
	// The focus goes back to the row's "Delete" button (as AddonRemoveDialog).
	function returnFocus(event: Event) {
		event.preventDefault();
		if (deleting) document.getElementById(`space-delete-${deleting.key}`)?.focus();
	}

	const dateOf = (iso: string | null) =>
		iso ? new Date(iso).toLocaleDateString(getLocale(), { dateStyle: 'long' }) : '';
</script>

<svelte:head><title>{m.admin_tab_spaces()} · Orrby</title></svelte:head>

<section aria-labelledby="spaces-title" class="grid gap-4">
	<div class="flex flex-wrap items-center justify-between gap-3">
		<div>
			<h2 id="spaces-title" class="text-xl font-bold">{m.admin_tab_spaces()}</h2>
			<p class="text-sm text-muted-foreground">{m.spaces_intro()}</p>
			<p class="text-sm text-muted-foreground">{m.spaces_admins_note()}</p>
		</div>
		<Button onclick={addSpace} disabled={status !== 'ready'}>
			<PlusIcon aria-hidden="true" />
			{m.spaces_new()}
		</Button>
	</div>

	{#if status === 'loading'}
		<Skeleton class="h-40 w-full" />
	{:else if status === 'error'}
		<div class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-4">
			<p class="flex-1">{m.spaces_load_error()}</p>
			<Button variant="secondary" onclick={load}>
				<RotateCcwIcon aria-hidden="true" />
				{m.action_retry()}
			</Button>
		</div>
	{:else}
		{#if live.length === 0}
			<div
				class="rounded-lg border border-dashed border-border p-6 text-center text-muted-foreground"
			>
				<FolderIcon class="mx-auto mb-2 size-6" aria-hidden="true" />
				{m.spaces_empty()}
			</div>
		{/if}
		<ul class="grid gap-3">
			{#each live as d (d.key)}
				{const row = $derived(rowOf(d.id))}
				<li
					class={cn(
						'grid gap-3 rounded-lg border border-border bg-card p-4',
						d.remove && 'opacity-60',
						changed(d) && 'border-primary'
					)}
				>
					<div class="flex flex-wrap items-center gap-2">
						<label class="sr-only" for="space-name-{d.key}">{m.spaces_name()}</label>
						<input
							id="space-name-{d.key}"
							class="h-9 min-w-0 flex-1 rounded-md border border-border-strong bg-background px-3 font-semibold"
							bind:value={d.name}
							maxlength={64}
							placeholder={m.spaces_name_placeholder()}
							disabled={d.remove}
						/>
						{#if changed(d)}
							<span class="rounded bg-warning-soft px-1.5 text-xs font-semibold">
								{d.remove ? m.groups_badge_removed() : m.admin_badge_changed()}
							</span>
						{/if}
						<Button
							id="space-delete-{d.key}"
							variant={d.remove ? 'secondary' : 'ghost'}
							size="sm"
							aria-pressed={d.id === null ? undefined : d.remove}
							onclick={() => askDelete(d)}
						>
							<Trash2Icon aria-hidden="true" />{m.groups_delete()}
						</Button>
					</div>
					{#if row}
						<p class="text-sm text-muted-foreground">
							{m.spaces_used({ used: formatBytes(row.usedBytes, getLocale()) })} ·
							{row.quota.bytes === null
								? m.spaces_quota_none()
								: m.spaces_quota({
										quota: formatBytes(row.quota.bytes, getLocale())
									})}
						</p>
					{/if}
					{#if failures[d.key]}
						<p role="alert" data-save-refusal class="text-sm text-destructive">
							{failures[d.key]}
						</p>
					{/if}
					<fieldset disabled={d.remove} class="grid gap-2">
						<legend class="mb-1 text-sm font-semibold">{m.spaces_access()}</legend>
						{#if d.access.length === 0}
							<p class="text-sm text-muted-foreground">{m.spaces_access_empty()}</p>
						{/if}
						<ul class="grid gap-1.5">
							{#each d.access as entry, i (`${entry.principal.kind}:${entry.principal.id}`)}
								<li class="flex flex-wrap items-center gap-2">
									<span class="min-w-0 flex-1 truncate">
										{principalName(entry.principal.kind, entry.principal.id)}
										<span class="text-xs text-muted-foreground">
											· {entry.principal.kind === 'group'
												? m.spaces_kind_group()
												: m.spaces_kind_user()}
										</span>
									</span>
									<select
										aria-label={m.spaces_level_of({
											name: principalName(
												entry.principal.kind,
												entry.principal.id
											)
										})}
										class="h-9 rounded-md border border-border-strong bg-background px-2 text-sm"
										bind:value={d.access[i].level}
									>
										{#each LEVELS as level (level.value)}
											<option value={level.value}>{level.label()}</option>
										{/each}
									</select>
									<Button
										variant="ghost"
										size="icon"
										aria-label={m.spaces_remove_entry({
											name: principalName(
												entry.principal.kind,
												entry.principal.id
											)
										})}
										onclick={() =>
											(d.access = d.access.filter((_, j) => j !== i))}
									>
										<XIcon aria-hidden="true" />
									</Button>
								</li>
							{/each}
						</ul>
						<div class="flex flex-wrap items-center gap-2">
							<select
								aria-label={m.spaces_add_who()}
								class="h-9 min-w-0 flex-1 rounded-md border border-border-strong bg-background px-2 text-sm"
								bind:value={
									() => pickOf(d.key).who,
									(v: string) => setPick(d.key, { who: v })
								}
							>
								<option value="">{m.spaces_add_who()}</option>
								<optgroup label={m.admin_tab_groups()}>
									{#each groups as g (g.id)}
										<option value="group:{g.id}">{g.name}</option>
									{/each}
								</optgroup>
								<optgroup label={m.spaces_people()}>
									{#each users as u (u.id)}
										<option value="user:{u.id}">{u.username}</option>
									{/each}
								</optgroup>
							</select>
							<select
								aria-label={m.spaces_add_level()}
								class="h-9 rounded-md border border-border-strong bg-background px-2 text-sm"
								bind:value={
									() => pickOf(d.key).level,
									(v: AccessLevel) => setPick(d.key, { level: v })
								}
							>
								{#each LEVELS as level (level.value)}
									<option value={level.value}>{level.label()}</option>
								{/each}
							</select>
							<Button
								variant="secondary"
								size="sm"
								disabled={!pickOf(d.key).who}
								onclick={() => addEntry(d)}
							>
								<PlusIcon aria-hidden="true" />
								{m.spaces_add()}
							</Button>
						</div>
						{#if notices[d.key]}
							<p role="status" class="text-sm text-muted-foreground">
								{notices[d.key]}
							</p>
						{/if}
					</fieldset>
					<QuotaFields
						bind:draft={d.quotaDraft}
						id="space-quota-{d.key}"
						title={m.spaces_quota_title()}
						noneLabel={m.spaces_quota_choice_none()}
						disabled={d.remove}
					/>
				</li>
			{/each}
		</ul>

		{#if deleted.length > 0}
			<section aria-labelledby="spaces-deleted" class="grid gap-2">
				<h3 id="spaces-deleted" class="font-semibold">{m.spaces_deleted_title()}</h3>
				<p class="text-sm text-muted-foreground">{m.spaces_deleted_hint()}</p>
				<ul class="grid gap-2">
					{#each deleted as d (d.key)}
						{const row = $derived(rowOf(d.id))}
						<li
							class={cn(
								'flex flex-wrap items-center gap-3 rounded-lg border border-border bg-card p-3',
								d.restore && 'border-primary'
							)}
						>
							<span class="min-w-0 flex-1">
								<span class="block font-semibold">{d.name}</span>
								<span class="block text-sm text-muted-foreground">
									{m.spaces_deleted_on({
										deleted: dateOf(row?.deletedAt ?? null),
										purge: dateOf(row?.purgeAt ?? null)
									})}
								</span>
							</span>
							{#if failures[d.key]}
								<p
									role="alert"
									data-save-refusal
									class="w-full text-sm text-destructive"
								>
									{failures[d.key]}
								</p>
							{/if}
							<Button
								variant={d.restore ? 'secondary' : 'ghost'}
								size="sm"
								aria-pressed={d.restore}
								onclick={() => (d.restore = !d.restore)}
							>
								<RotateCcwIcon aria-hidden="true" />
								{m.spaces_restore()}
							</Button>
							{#if d.restore}
								<span class="rounded bg-warning-soft px-1.5 text-xs font-semibold">
									{m.spaces_restore_planned()}
								</span>
							{/if}
						</li>
					{/each}
				</ul>
			</section>
		{/if}
	{/if}
</section>

<Dialog.Root bind:open={deleteOpen}>
	<Dialog.Content onOpenAutoFocus={focusFirstControl} onCloseAutoFocus={returnFocus}>
		<form class="grid gap-4" onsubmit={confirmDelete}>
			<Dialog.Header>
				<Dialog.Title>{m.spaces_delete_title({ name: deleting?.name ?? '' })}</Dialog.Title>
				<Dialog.Description>{m.spaces_delete_text()}</Dialog.Description>
			</Dialog.Header>
			<label class="grid gap-1.5 text-sm">
				<span class="font-semibold">
					{m.spaces_delete_type({ name: deleting?.name ?? '' })}
				</span>
				<input
					class="h-10 rounded-md border border-border-strong bg-background px-3"
					bind:value={typed}
					autocomplete="off"
				/>
			</label>
			<Dialog.Footer>
				<Dialog.Close type="button" class={buttonVariants({ variant: 'secondary' })}>
					{m.spaces_delete_cancel()}
				</Dialog.Close>
				<Button type="submit" variant="destructive" disabled={!matches}>
					{m.spaces_delete_confirm()}
				</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>

<SaveBar />
