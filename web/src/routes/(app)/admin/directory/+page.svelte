<script lang="ts">
	import ArrowLeftIcon from '@lucide/svelte/icons/arrow-left';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import Undo2Icon from '@lucide/svelte/icons/undo-2';
	import { toast } from 'svelte-sonner';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { api, ApiError } from '#lib/api/index.ts';
	import type { DirectoryConflict, DirectoryDecision } from '#lib/api/types.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import Field from '#lib/components/auth/Field.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import {
		actionsOf,
		activeDirectory,
		linkRemoved,
		sourceWordOf,
		linkConfirmed,
		needsTypedName,
		refusalOf,
		refusalText,
		renameProblem,
		rowText,
		stepsOf
	} from '#lib/directory/conflicts.ts';
	import { pending } from '#lib/forms/pending.svelte.ts';
	import SaveBar from '#lib/forms/SaveBar.svelte';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Administration > Users > To link (#306): the names that exist in the
	 * directory (or at the SSO provider) and already in Orrby. Orrby never
	 * merges two accounts by itself. For each name the administrator chooses
	 * Link, Rename the local one, or Ignore, after a clear confirmation; the
	 * choice is only pending, and the page's "Save" bar sends them all (the
	 * leave guard asks first, as on the other pages).
	 */
	let conflicts = $state.raw<DirectoryConflict[]>([]);
	let status = $state<'loading' | 'ready' | 'error'>('loading');
	let decisions = $state<Record<number, DirectoryDecision>>({});
	let failures = $state<Record<number, string>>({});

	async function expired() {
		pending.abandon();
		session.expire();
		await goto(resolve('/login'));
	}

	async function load() {
		try {
			conflicts = (await api.directory.listConflicts()).conflicts;
			// A decision on a name that is gone is dropped.
			decisions = Object.fromEntries(
				Object.entries(decisions).filter(([id]) =>
					conflicts.some((c) => c.id === Number(id))
				)
			);
			status = 'ready';
		} catch (error) {
			if (error instanceof ApiError && error.status === 401) await expired();
			else status = 'error';
		}
	}
	$effect(() => {
		void load();
	});

	const steps = $derived(stepsOf(conflicts, decisions));
	const open = $derived(conflicts.filter((c) => !c.ignored));
	const ignored = $derived(conflicts.filter((c) => c.ignored));

	function choose(conflict: DirectoryConflict, decision: DirectoryDecision) {
		decisions = { ...decisions, [conflict.id]: decision };
		delete failures[conflict.id];
		pending.nudge();
	}
	function undo(conflict: DirectoryConflict) {
		const next = { ...decisions };
		delete next[conflict.id];
		decisions = next;
		delete failures[conflict.id];
	}

	async function save(): Promise<boolean | void> {
		const next: Record<number, string> = {};
		const left = { ...decisions };
		let done = 0;
		for (const { conflict, decision } of steps) {
			try {
				await api.directory.decideConflict(conflict.id, decision);
				delete left[conflict.id];
				done++;
			} catch (error) {
				const refusal = refusalOf(error);
				if (refusal === 'session') return void (await expired());
				next[conflict.id] = refusalText(refusal);
				// The window was closed: the next ones would ask again.
				if (refusal === 'cancelled') break;
				// A name that changed meanwhile has nothing left to decide.
				if (refusal === 'stale') delete left[conflict.id];
			}
		}
		decisions = left;
		failures = next;
		await load();
		if (Object.keys(next).length === 0) toast.success(m.directory_saved());
		else toast.error(m.admin_save_partial({ done, failed: Object.keys(next).length }));
		// A refused decision may leave nothing pending (a name that changed meanwhile): the person still sees why.
		return Object.keys(next).length === 0;
	}
	function discard() {
		decisions = {};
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

	// The dialog of a choice: one at a time.
	let asking = $state<{ conflict: DirectoryConflict; mode: 'link' | 'rename' | 'ignore' } | null>(
		null
	);
	let typed = $state('');
	let rename = $state('');
	let dialogOpen = $state(false);
	let renameError = $state<string | null>(null);
	function ask(conflict: DirectoryConflict, mode: 'link' | 'rename' | 'ignore') {
		asking = { conflict, mode };
		typed = '';
		rename = '';
		renameError = null;
		dialogOpen = true;
	}
	const takenNames = $derived(conflicts.map((c) => c.local?.name ?? '').filter((n) => n !== ''));
	const typedWrong = $derived(
		asking?.mode === 'link' && typed !== '' && !linkConfirmed(asking.conflict, typed)
	);

	function confirm(event: SubmitEvent) {
		event.preventDefault();
		if (!asking) return;
		const { conflict, mode } = asking;
		if (mode === 'link') {
			if (!linkConfirmed(conflict, typed)) return;
			choose(
				conflict,
				needsTypedName(conflict) ? { kind: 'link', confirmName: typed } : { kind: 'link' }
			);
		} else if (mode === 'rename') {
			const problem = renameProblem(conflict, rename, takenNames);
			if (problem) {
				renameError = problem === 'taken' ? m.directory_rename_taken() : m.err_required();
				return;
			}
			choose(conflict, { kind: 'rename', name: rename.trim() });
		} else {
			choose(conflict, { kind: 'ignore' });
		}
		dialogOpen = false;
	}

	const kindWord = (c: DirectoryConflict) =>
		c.kind === 'user' ? m.directory_word_user() : m.directory_word_group();
	const sourceWord = (c: DirectoryConflict) => sourceWordOf(c, m.directory_source_ldap());
	// 1.11.0: the directory added now; a row of another one cannot be linked.
	const active = $derived(activeDirectory(session.addons.map((a) => a.id)));
	const choiceText = (decision: DirectoryDecision) =>
		decision.kind === 'link'
			? m.directory_choice_link()
			: decision.kind === 'rename'
				? m.directory_choice_rename({ name: decision.name })
				: m.directory_choice_ignore();
</script>

<svelte:head>
	<title>{m.directory_title()} · {m.admin_title()} · Orrby</title>
</svelte:head>

<section aria-labelledby="directory-title" class="mx-auto flex max-w-3xl flex-col gap-4">
	<a
		href={resolve('/(app)/admin/users')}
		class="inline-flex w-fit items-center gap-1.5 text-sm font-semibold text-primary-ink hover:underline"
	>
		<ArrowLeftIcon class="size-4" aria-hidden="true" />
		{m.directory_back()}
	</a>
	<div>
		<h2 id="directory-title" class="text-xl font-bold">{m.directory_title()}</h2>
		<p class="text-muted-foreground">{m.directory_intro()}</p>
	</div>

	{#if status === 'loading'}
		<div class="flex flex-col gap-2" aria-busy="true" aria-label={m.state_loading()}>
			{#each [0, 1, 2] as row (row)}<Skeleton class="h-20 w-full" />{/each}
		</div>
	{:else if status === 'error'}
		<div class="flex flex-wrap items-center gap-3 rounded-lg border border-border-strong p-4">
			<p class="flex-1">{m.directory_error()}</p>
			<Button variant="secondary" onclick={load}>
				<RotateCcwIcon aria-hidden="true" />
				{m.action_retry()}
			</Button>
		</div>
	{:else if conflicts.length === 0}
		<p class="rounded-lg border border-border p-4 text-muted-foreground" data-empty>
			{m.directory_empty()}
		</p>
	{:else}
		<ul class="flex flex-col gap-3" aria-label={m.directory_title()}>
			{#each open as c (c.id)}
				{const decision = $derived(decisions[c.id])}
				<li
					class="flex flex-col gap-3 rounded-lg border border-border bg-card p-4"
					data-conflict={c.id}
				>
					<div class="flex flex-wrap items-center gap-2">
						<span class="rounded bg-accent px-1.5 text-xs font-semibold">
							{c.kind === 'user' ? m.directory_kind_user() : m.directory_kind_group()}
						</span>
						{#if c.local?.isAdmin}
							<span class="rounded bg-warning-soft px-1.5 text-xs font-semibold">
								{m.directory_local_admin()}
							</span>
						{/if}
						{#if decision}
							<span
								class="rounded bg-primary-soft px-1.5 text-xs font-semibold text-primary-ink"
							>
								{choiceText(decision)}
							</span>
						{/if}
					</div>
					<p>
						{rowText(c, sourceWord(c), kindWord(c))}
					</p>
					{#if failures[c.id]}
						<p role="alert" data-save-refusal class="text-sm text-destructive">
							{failures[c.id]}
						</p>
					{/if}
					<div class="flex flex-wrap gap-2">
						{#if decision}
							<Button
								type="button"
								variant="secondary"
								size="sm"
								onclick={() => undo(c)}
							>
								<Undo2Icon aria-hidden="true" />
								{m.directory_action_undo({ name: c.wantedName })}
							</Button>
						{:else}
							{#if actionsOf(c).includes('link')}
								<Button
									type="button"
									size="sm"
									disabled={linkRemoved(c, active)}
									title={linkRemoved(c, active)
										? m.conflict_directory_removed()
										: undefined}
									onclick={() => ask(c, 'link')}
								>
									{m.directory_action_link()}
								</Button>
							{/if}
							{#if actionsOf(c).includes('rename')}
								<Button
									type="button"
									variant="secondary"
									size="sm"
									onclick={() => ask(c, 'rename')}
								>
									{m.directory_action_rename()}
								</Button>
							{/if}
							<Button
								type="button"
								variant="secondary"
								size="sm"
								onclick={() => ask(c, 'ignore')}
							>
								{m.directory_action_ignore()}
							</Button>
						{/if}
					</div>
					{#if !decision && actionsOf(c).includes('link') && linkRemoved(c, active)}
						<p class="text-sm text-muted-foreground" data-link-removed>
							{m.conflict_directory_removed()}
						</p>
					{/if}
				</li>
			{/each}
			{#each ignored as c (c.id)}
				<li
					class="flex items-center gap-2 rounded-lg border border-dashed border-border p-3 text-muted-foreground"
				>
					<span class="rounded bg-accent px-1.5 text-xs font-semibold">
						{m.directory_ignored()}
					</span>
					<span>{c.wantedName}</span>
				</li>
			{/each}
		</ul>
	{/if}
</section>

<Dialog.Root bind:open={dialogOpen}>
	<Dialog.Content onOpenAutoFocus={focusFirstControl}>
		{#if asking}
			{const c = $derived(asking.conflict)}
			<form class="grid gap-4" onsubmit={confirm}>
				<Dialog.Header>
					<Dialog.Title>
						{#if asking.mode === 'link'}{m.directory_link_title({ name: c.wantedName })}
						{:else if asking.mode === 'rename'}{m.directory_rename_title({
								name: c.local?.name ?? ''
							})}
						{:else}{m.directory_ignore_title({ name: c.wantedName })}{/if}
					</Dialog.Title>
					<Dialog.Description>
						{#if asking.mode === 'link'}
							{c.kind === 'user' ? m.directory_link_user() : m.directory_link_group()}
						{:else if asking.mode === 'rename'}
							{m.directory_rename_text({ wanted: c.wantedName })}
						{:else}
							{m.directory_ignore_text()}
						{/if}
					</Dialog.Description>
				</Dialog.Header>
				{#if asking.mode === 'link' && needsTypedName(c)}
					<p class="text-sm font-semibold text-warning">{m.directory_link_admin()}</p>
					<Field
						id="directory-confirm"
						label={m.directory_link_confirm_label()}
						bind:value={typed}
						error={typedWrong ? m.directory_link_confirm_wrong() : null}
						autocomplete="off"
						autocapitalize="off"
						spellcheck={false}
					/>
				{:else if asking.mode === 'rename'}
					<Field
						id="directory-rename"
						label={m.directory_rename_label()}
						bind:value={rename}
						error={renameError}
						autocomplete="off"
						autocapitalize="off"
						spellcheck={false}
					/>
				{/if}
				<Dialog.Footer>
					<Dialog.Close type="button" class={buttonVariants({ variant: 'secondary' })}>
						{m.action_cancel()}
					</Dialog.Close>
					<Button
						type="submit"
						variant={asking.mode === 'link' ? 'destructive' : 'primary'}
						disabled={asking.mode === 'link' && !linkConfirmed(c, typed)}
					>
						{asking.mode === 'link'
							? m.directory_link_go()
							: asking.mode === 'rename'
								? m.directory_rename_go()
								: m.directory_ignore_go()}
					</Button>
				</Dialog.Footer>
			</form>
		{/if}
	</Dialog.Content>
</Dialog.Root>

<SaveBar />
