<script lang="ts">
	import ChevronDownIcon from '@lucide/svelte/icons/chevron-down';
	import { groupGoneFromDirectory } from '#lib/admin/directory-users.ts';
	import PlusIcon from '@lucide/svelte/icons/plus';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import UsersIcon from '@lucide/svelte/icons/users';
	import XIcon from '@lucide/svelte/icons/x';
	import { toast } from 'svelte-sonner';
	import { resolve } from '$app/paths';
	import { api, ApiError } from '#lib/api/index.ts';
	import type {
		EntryLevel,
		Group,
		GroupDetail,
		LinkPermissionSetting,
		User
	} from '#lib/api/types.ts';
	import {
		groupDraftOf,
		groupStep,
		NO_QUOTA,
		orderSteps,
		type GroupDraft,
		type GroupStep
	} from '#lib/admin/teams-pending.ts';
	import { quotaDraftOf } from '#lib/admin/quotas.ts';
	import QuotaFields from '#lib/components/admin/QuotaFields.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import SaveBar from '#lib/forms/SaveBar.svelte';
	import { formatBytes } from '#lib/i18n/format.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';

	/*
	 * Administration > Groups (#272), as the validated board: each group is a
	 * row with its members count, its quota (#274, edited here) and its
	 * source; opened, it shows its members (added by a search) and the
	 * access it gives. One request lists the groups; a group's detail is
	 * read once, when it is opened (not 1 + N requests). Every change waits
	 * for "Save" (owner's decision, 2026-11-15); a directory group keeps its
	 * name and members and is not deleted.
	 */
	let users = $state<User[]>([]);
	let list = $state<Group[]>([]);
	let details = $state<Record<number, GroupDetail>>({});
	let detailFailed = $state<Record<number, boolean>>({});
	let saved = $state<GroupDraft[]>([]);
	let drafts = $state<GroupDraft[]>([]);
	let open = $state<Record<string, boolean>>({});
	let status = $state<'loading' | 'ready' | 'error'>('loading');
	let failures = $state<Record<string, string>>({});
	let fresh = 0;

	/** A row before its detail is read: its members are not known yet, and not changed. */
	const draftOfRow = (g: Group): GroupDraft => ({
		key: `g${g.id}`,
		id: g.id,
		name: g.name,
		memberIds: [],
		linkPermission: g.linkPermission,
		quota: { ...g.quota },
		quotaDraft: quotaDraftOf(g.quota, getLocale()),
		remove: false,
		readOnly: g.source !== 'local'
	});

	async function load() {
		status = 'loading';
		try {
			const [groups, people] = await Promise.all([
				api.teams.groups.listGroups(),
				api.listUsers()
			]);
			users = people.users;
			list = groups.groups;
			details = {};
			detailFailed = {};
			saved = groups.groups.map(draftOfRow);
			drafts = groups.groups.map(draftOfRow);
			status = 'ready';
			// The groups open before a save are read again.
			for (const g of groups.groups) if (open[`g${g.id}`]) void readDetail(g.id);
		} catch {
			status = 'error';
		}
	}
	$effect(() => {
		void load();
	});

	async function readDetail(id: number) {
		detailFailed[id] = false;
		try {
			const detail = await api.teams.groups.getGroup(id);
			details[id] = detail;
			const draft = groupDraftOf(detail, getLocale());
			const i = saved.findIndex((s) => s.key === draft.key);
			if (i >= 0) saved[i] = draft;
			const d = drafts.find((x) => x.key === draft.key);
			if (d) d.memberIds = [...draft.memberIds];
		} catch {
			detailFailed[id] = true;
		}
	}

	function toggleOpen(d: GroupDraft) {
		open[d.key] = !open[d.key];
		if (open[d.key] && d.id !== null && !details[d.id]) void readDetail(d.id);
	}

	const rowOf = (d: GroupDraft) => list.find((g) => g.id === d.id);
	const loaded = (d: GroupDraft) => d.id === null || !!details[d.id];
	const savedOf = (key: string) => saved.find((g) => g.key === key);
	const steps = $derived(orderSteps<GroupStep>(drafts.map((d) => groupStep(savedOf(d.key), d))));
	const changed = (d: GroupDraft) => steps.some((s) => s.key === d.key);
	const countOf = (d: GroupDraft) =>
		loaded(d) ? d.memberIds.length : (rowOf(d)?.memberCount ?? 0);

	function messageOf(error: unknown): string {
		if (error instanceof ApiError) {
			const code = error.fields?.name;
			if (code === 'taken') return m.groups_error_taken();
			if (code === 'required') return m.groups_error_required();
			if (code === 'too_long') return m.groups_error_too_long();
			if (code) return m.groups_error_invalid();
			if (error.code === 'group_from_directory') return m.groups_error_directory();
			if (Object.keys(error.fields ?? {}).some((k) => k.startsWith('quota')))
				return m.quotas_bytes_invalid();
		}
		return m.groups_error_failed();
	}

	async function save(): Promise<boolean> {
		const next: Record<string, string> = {};
		let done = 0;
		for (const step of steps) {
			try {
				if (step.kind === 'create') await api.teams.groups.createGroup(step.request);
				else if (step.kind === 'update')
					await api.teams.groups.updateGroup(step.id, step.request);
				else await api.teams.groups.deleteGroup(step.id);
				done++;
			} catch (error) {
				next[step.key] = messageOf(error);
			}
		}
		const failedDrafts = drafts.filter((d) => next[d.key]);
		await load();
		// What failed stays on the page, with its message.
		for (const d of failedDrafts) {
			const i = drafts.findIndex((x) => x.key === d.key);
			if (i >= 0) drafts[i] = d;
			else drafts.push(d);
		}
		failures = next;
		if (Object.keys(next).length === 0) toast.success(m.admin_save_done());
		else toast.error(m.admin_save_partial({ done, failed: Object.keys(next).length }));
		// A refused change may leave nothing pending (a group that could not be deleted is read again): the person still sees why.
		return Object.keys(next).length === 0;
	}

	function discard() {
		drafts = saved.map((g) => ({ ...g, memberIds: [...g.memberIds] }));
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

	function addGroup() {
		fresh++;
		const key = `new${fresh}`;
		drafts.push({
			key,
			id: null,
			name: '',
			memberIds: [],
			linkPermission: 'default',
			quota: NO_QUOTA,
			quotaDraft: quotaDraftOf(NO_QUOTA),
			remove: false,
			readOnly: false
		});
		open[key] = true;
		queueMicrotask(() => document.getElementById(`group-name-${key}`)?.focus());
	}

	// The member search of each open group.
	let queries = $state<Record<string, string>>({});
	const fold = (s: string) => s.trim().toLowerCase();
	const nameOfUser = (id: number) => users.find((u) => u.id === id)?.username ?? '?';
	const matchesOf = (d: GroupDraft) => {
		const q = fold(queries[d.key] ?? '');
		if (!q) return [];
		return users
			.filter((u) => !d.memberIds.includes(u.id) && fold(u.username).includes(q))
			.slice(0, 8);
	};
	const alreadyOf = (d: GroupDraft) => {
		const q = fold(queries[d.key] ?? '');
		return q
			? users.find((u) => d.memberIds.includes(u.id) && fold(u.username) === q)
			: undefined;
	};
	function addMember(d: GroupDraft, id: number) {
		if (!d.memberIds.includes(id)) d.memberIds = [...d.memberIds, id];
		queries[d.key] = '';
		queueMicrotask(() => document.getElementById(`group-search-${d.key}`)?.focus());
	}
	function addFirstMatch(event: KeyboardEvent, d: GroupDraft) {
		if (event.key !== 'Enter') return;
		event.preventDefault();
		const first = matchesOf(d)[0];
		if (first) addMember(d, first.id);
	}

	// The delete dialog: a simple confirmation (owner's decision, 2026-11-25).
	let deleting = $state<GroupDraft | null>(null);
	let deleteOpen = $state(false);
	function askDelete(d: GroupDraft) {
		if (d.id === null) {
			drafts = drafts.filter((x) => x.key !== d.key);
			return;
		}
		if (d.remove) {
			d.remove = false;
			return;
		}
		deleting = d;
		deleteOpen = true;
	}
	function confirmDelete(event: Event) {
		event.preventDefault();
		if (deleting) deleting.remove = true;
		deleteOpen = false;
	}
	function returnFocus(event: Event) {
		event.preventDefault();
		if (deleting) document.getElementById(`group-delete-${deleting.key}`)?.focus();
	}

	const LINK_OPTIONS: { value: LinkPermissionSetting; label: () => string }[] = [
		{ value: 'default', label: m.admin_links_setting_default },
		{ value: 'allowed', label: m.admin_links_setting_allowed },
		{ value: 'forbidden', label: m.admin_links_setting_forbidden }
	];
	const LEVEL_LABELS: Record<EntryLevel, () => string> = {
		full: m.spaces_level_full,
		write: m.spaces_level_write,
		read: m.spaces_level_read,
		drop: m.spaces_level_drop,
		none: m.spaces_level_none
	};
	const quotaOf = (g: Group | undefined) =>
		!g || g.quota.bytes === null
			? m.spaces_quota_none()
			: m.spaces_quota({ quota: formatBytes(g.quota.bytes, getLocale()) });
</script>

<svelte:head><title>{m.admin_tab_groups()} · Orrby</title></svelte:head>

<section aria-labelledby="groups-title" class="grid gap-4">
	<div class="flex flex-wrap items-center justify-between gap-3">
		<div>
			<h2 id="groups-title" class="text-xl font-bold">{m.admin_tab_groups()}</h2>
			<p class="text-sm text-muted-foreground">{m.groups_intro()}</p>
		</div>
		<Button onclick={addGroup} disabled={status !== 'ready'}>
			<PlusIcon aria-hidden="true" />
			{m.groups_new()}
		</Button>
	</div>

	{#if status === 'loading'}
		<Skeleton class="h-32 w-full" />
	{:else if status === 'error'}
		<div class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-4">
			<p class="flex-1">{m.groups_load_error()}</p>
			<Button variant="secondary" onclick={load}>
				<RotateCcwIcon aria-hidden="true" />
				{m.action_retry()}
			</Button>
		</div>
	{:else if drafts.length === 0}
		<div
			class="rounded-lg border border-dashed border-border p-6 text-center text-muted-foreground"
		>
			<UsersIcon class="mx-auto mb-2 size-6" aria-hidden="true" />
			{m.groups_empty()}
		</div>
	{:else}
		<ul class="grid gap-3">
			{#each drafts as d (d.key)}
				{const row = $derived(rowOf(d))}
				{const detail = $derived(d.id === null ? undefined : details[d.id])}
				<li
					class={cn(
						'grid gap-3 rounded-lg border border-border bg-card p-3 md:p-4',
						d.remove && 'opacity-60',
						changed(d) && 'border-primary'
					)}
				>
					<div class="flex flex-wrap items-center gap-2">
						<button
							type="button"
							class="inline-flex size-9 shrink-0 items-center justify-center rounded-md hover:bg-accent pointer-coarse:size-11"
							aria-expanded={!!open[d.key]}
							aria-controls="group-panel-{d.key}"
							aria-label={d.name || m.groups_name_placeholder()}
							onclick={() => toggleOpen(d)}
						>
							<ChevronDownIcon
								class={cn(
									'size-4 transition-transform',
									!open[d.key] && '-rotate-90'
								)}
								aria-hidden="true"
							/>
						</button>
						<label class="sr-only" for="group-name-{d.key}">{m.groups_name()}</label>
						<input
							id="group-name-{d.key}"
							class="h-9 min-w-0 flex-1 basis-40 rounded-md border border-border-strong bg-background px-3 font-semibold disabled:opacity-70"
							bind:value={d.name}
							maxlength={64}
							placeholder={m.groups_name_placeholder()}
							disabled={d.readOnly || d.remove}
						/>
						<span class="text-sm text-muted-foreground">
							{m.groups_member_count({ count: countOf(d) })} · {quotaOf(row)}
						</span>
						{#if d.readOnly}
							<span class="rounded bg-accent px-1.5 text-xs font-semibold">
								{m.groups_directory()}
							</span>
						{/if}
						{#if row && groupGoneFromDirectory(row)}
							<span
								class="rounded bg-warning-soft px-1.5 text-xs font-semibold"
								data-group-gone
							>
								{m.users_badge_gone()}
							</span>
						{/if}
						{#if changed(d)}
							<span class="rounded bg-warning-soft px-1.5 text-xs font-semibold">
								{d.remove ? m.groups_badge_removed() : m.admin_badge_changed()}
							</span>
						{/if}
						<Button
							id="group-delete-{d.key}"
							variant={d.remove ? 'secondary' : 'ghost'}
							size="sm"
							aria-pressed={d.id === null ? undefined : d.remove}
							disabled={d.readOnly}
							title={d.readOnly ? m.groups_directory_locked() : undefined}
							onclick={() => askDelete(d)}
						>
							<Trash2Icon aria-hidden="true" />{m.groups_delete()}
						</Button>
					</div>
					{#if failures[d.key]}
						<p role="alert" data-save-refusal class="text-sm text-destructive">
							{failures[d.key]}
						</p>
					{/if}
					{#if open[d.key]}
						<div id="group-panel-{d.key}" class="grid gap-4 md:ps-11">
							{#if !loaded(d)}
								{#if d.id !== null && detailFailed[d.id]}
									<p class="flex flex-wrap items-center gap-2 text-sm">
										{m.groups_detail_error()}
										<Button
											variant="secondary"
											size="sm"
											onclick={() => d.id !== null && readDetail(d.id)}
										>
											<RotateCcwIcon aria-hidden="true" />{m.action_retry()}
										</Button>
									</p>
								{:else}
									<Skeleton class="h-16 w-full" />
								{/if}
							{:else}
								<fieldset disabled={d.readOnly || d.remove} class="grid gap-2">
									<legend class="mb-1 text-sm font-semibold">
										{m.groups_members()}
									</legend>
									{#if d.memberIds.length === 0}
										<p class="text-sm text-muted-foreground">
											{m.groups_members_none()}
										</p>
									{:else}
										<ul class="flex flex-wrap gap-2">
											{#each d.memberIds as id (id)}
												<li
													class="inline-flex min-h-9 items-center gap-1 rounded-full border border-border bg-primary-soft ps-3 text-sm pointer-coarse:min-h-11"
												>
													{nameOfUser(id)}
													{#if !d.readOnly}
														<Button
															variant="ghost"
															size="icon"
															class="size-8 rounded-full"
															aria-label={m.groups_member_remove({
																name: nameOfUser(id)
															})}
															onclick={() =>
																(d.memberIds = d.memberIds.filter(
																	(x) => x !== id
																))}
														>
															<XIcon aria-hidden="true" />
														</Button>
													{/if}
												</li>
											{/each}
										</ul>
									{/if}
									{#if !d.readOnly}
										<label class="grid gap-1 text-sm md:max-w-sm">
											<span>{m.groups_members_search()}</span>
											<input
												id="group-search-{d.key}"
												type="search"
												class="h-9 rounded-md border border-border-strong bg-background px-3"
												placeholder={m.groups_members_search_placeholder()}
												autocomplete="off"
												bind:value={
													() => queries[d.key] ?? '',
													(v: string) => (queries[d.key] = v)
												}
												onkeydown={(e) => addFirstMatch(e, d)}
											/>
										</label>
										{const already = $derived(alreadyOf(d))}
										{#if already}
											<p role="status" class="text-sm text-muted-foreground">
												{m.groups_member_already({
													name: already.username
												})}
											</p>
										{:else if (queries[d.key] ?? '').trim()}
											{const matches = $derived(matchesOf(d))}
											{#if matches.length === 0}
												<p
													role="status"
													class="text-sm text-muted-foreground"
												>
													{m.groups_members_no_match()}
												</p>
											{:else}
												<ul class="flex flex-wrap gap-2">
													{#each matches as u (u.id)}
														<li>
															<Button
																variant="secondary"
																size="sm"
																onclick={() => addMember(d, u.id)}
															>
																<PlusIcon aria-hidden="true" />
																{m.groups_member_add({
																	name: u.username
																})}
															</Button>
														</li>
													{/each}
												</ul>
											{/if}
										{/if}
									{/if}
								</fieldset>
								<div class="grid gap-1.5">
									<h3 class="text-sm font-semibold">{m.groups_access()}</h3>
									{#if !detail || detail.access.length === 0}
										<p class="text-sm text-muted-foreground">
											{m.groups_access_empty()}
										</p>
									{:else}
										<ul class="grid gap-1 text-sm">
											{#each detail.access as a (`${a.spaceId}:${a.nodeId}`)}
												<li class="flex flex-wrap gap-x-2">
													<span class="font-semibold">
														{a.spaceName}{a.path ? `/${a.path}` : ''}
													</span>
													<span class="text-muted-foreground">
														{LEVEL_LABELS[a.level]()}
													</span>
												</li>
											{/each}
										</ul>
									{/if}
									<a
										class="text-sm text-primary underline"
										href={resolve('/(app)/admin/spaces')}
									>
										{m.groups_access_manage()}
									</a>
								</div>
							{/if}
							<QuotaFields
								bind:draft={d.quotaDraft}
								id="group-quota-{d.key}"
								title={m.groups_quota_title()}
								noneLabel={m.groups_quota_choice_none()}
								unlimited
								disabled={d.remove}
							/>
							<label class="flex flex-wrap items-center gap-2 text-sm">
								<span class="font-semibold">{m.groups_links()}</span>
								<select
									class="h-9 rounded-md border border-border-strong bg-background px-2"
									bind:value={d.linkPermission}
									disabled={d.remove}
								>
									{#each LINK_OPTIONS as option (option.value)}
										<option value={option.value}>{option.label()}</option>
									{/each}
								</select>
							</label>
						</div>
					{/if}
				</li>
			{/each}
		</ul>
	{/if}
</section>

<Dialog.Root bind:open={deleteOpen}>
	<Dialog.Content onOpenAutoFocus={focusFirstControl} onCloseAutoFocus={returnFocus}>
		<form class="grid gap-4" onsubmit={confirmDelete}>
			<Dialog.Header>
				<Dialog.Title>{m.groups_delete_title({ name: deleting?.name ?? '' })}</Dialog.Title>
				<Dialog.Description>{m.groups_delete_text()}</Dialog.Description>
			</Dialog.Header>
			<Dialog.Footer>
				<Dialog.Close type="button" class={buttonVariants({ variant: 'secondary' })}>
					{m.spaces_delete_cancel()}
				</Dialog.Close>
				<Button type="submit" variant="destructive">{m.groups_delete()}</Button>
			</Dialog.Footer>
		</form>
	</Dialog.Content>
</Dialog.Root>

<SaveBar />
