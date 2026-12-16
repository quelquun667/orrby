<script lang="ts">
	import XIcon from '@lucide/svelte/icons/x';
	import { tick, untrack } from 'svelte';
	import { beforeNavigate, goto } from '$app/navigation';
	import { toast } from 'svelte-sonner';
	import { ApiError } from '#lib/api/client.ts';
	import type { Principal } from '#lib/api/types.ts';
	import { session } from '#lib/auth/session.svelte.ts';
	import PrincipalSearch from '#lib/components/admin/PrincipalSearch.svelte';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { focusFirstControl } from '#lib/components/ui/dialog/focus.ts';
	import * as m from '#lib/paraglide/messages.js';
	import type { ShareLevel } from '../../addons/shared/sharing';
	import {
		addEntry,
		changeCount,
		idsOf,
		isDirty,
		isFull,
		keyOf,
		removeEntry,
		setLevel,
		sorted,
		toRequest,
		type Draft,
		type ShareOps
	} from './model.ts';

	/*
	 * The dialog "Share" of a calendar or a list (1.9.0), the same for both.
	 * Nothing is sent before "Save": the draft is kept here, a bar says there are
	 * unsaved changes, and closing the dialog with a draft asks with three
	 * buttons (Stay, Leave without saving, Save and leave). A refusal of the
	 * server keeps the dialog open with the reason. The count of people who
	 * would have access is an administrator's: for anyone else the dialog never
	 * asks for it and shows no figure (a count is a way to learn who is in a
	 * group). The browser's back button and closing the tab go through the same
	 * guard while there is a draft: the first asks with the three buttons, the
	 * second shows the browser's own warning.
	 */
	let {
		open = $bindable(false),
		name,
		ops,
		isAdmin = session.user?.isAdmin === true,
		onsaved
	}: {
		open: boolean;
		/** The name of the calendar or the list, for the title. */
		name: string;
		ops: ShareOps;
		isAdmin?: boolean;
		/** The sharing was saved: the screen reads itself again. */
		onsaved?: () => void;
	} = $props();

	const PREVIEW_MS = 300;

	let phase = $state<'loading' | 'ready' | 'failed'>('loading');
	let saved = $state.raw<Draft>([]);
	let draft = $state.raw<Draft>([]);
	/** The count the server last gave for the draft (administrators only). */
	let people = $state<number | null>(null);
	let busy = $state(false);
	let problem = $state<string | null>(null);
	let leaving = $state(false);
	/**
	 * Where a navigation held back by the guard was going; null for a plain close.
	 * `delta` is how far a back or forward button was going in the history
	 * (null for a link): the way on is then a step in the history, not a new
	 * page added to it.
	 */
	let destination: { url: URL | null; delta: number | null } | null = null;
	let search = $state<{ focus: () => void } | null>(null);
	let turn = 0;
	let timer: ReturnType<typeof setTimeout> | undefined;
	let previewTurn = 0;

	const dirty = $derived(isDirty(saved, draft));
	const changes = $derived(changeCount(saved, draft));
	const full = $derived(isFull(draft));

	// A fresh dialog each time it opens.
	$effect(() => {
		if (!open) return;
		const mine = ++turn;
		untrack(() => {
			phase = 'loading';
			problem = null;
			leaving = false;
			people = null;
			saved = [];
			draft = [];
		});
		ops.load().then(
			(answer) => {
				if (mine !== turn) return;
				saved = sorted(answer.entries);
				draft = saved;
				people = isAdmin ? (answer.people ?? null) : null;
				phase = 'ready';
				// The focus moves to the field of people once there is one to use.
				void tick().then(() => {
					const box = document.querySelector(
						'[data-slot="dialog-content"][data-state="open"]'
					);
					const at = document.activeElement;
					if (box && (at === box || !(at instanceof HTMLInputElement))) search?.focus();
				});
			},
			() => {
				if (mine === turn) phase = 'failed';
			}
		);
		return () => {
			clearTimeout(timer);
			previewTurn++;
		};
	});

	// The back button (or any navigation) with a draft is held back and the
	// three-button window asks. Closing the tab is the browser's warning.
	beforeNavigate((navigation) => {
		if (!open || !dirty || navigation.type === 'leave') return;
		navigation.cancel();
		destination = {
			url: navigation.to?.url ?? null,
			delta: navigation.type === 'popstate' ? (navigation.delta ?? null) : null
		};
		leaving = true;
	});

	$effect(() => {
		if (!open || !dirty) return;
		const warn = (event: BeforeUnloadEvent) => {
			event.preventDefault();
			// Older browsers need a value to show their warning.
			event.returnValue = '';
		};
		window.addEventListener('beforeunload', warn);
		return () => window.removeEventListener('beforeunload', warn);
	});

	/**
	 * After the guard let the person go: on to the held-back destination, if any.
	 * A back or forward button goes on by the same step in the history, so the
	 * next press of the button goes to the page before, not to this one; the
	 * page it was going to may even be outside Orrby, with no URL to give.
	 */
	function goOn() {
		const target = destination;
		destination = null;
		if (!target) return;
		if (target.delta) history.go(target.delta);
		// eslint-disable-next-line svelte/no-navigation-without-resolve -- the URL comes from a resolved navigation
		else if (target.url) void goto(target.url);
	}

	/** The count for the draft, 300 ms after the last change, for an administrator. */
	function schedulePreview() {
		if (!isAdmin) return;
		clearTimeout(timer);
		const mine = ++previewTurn;
		timer = setTimeout(() => {
			const { user, group } = idsOf(draft);
			ops.preview(user, group).then(
				(answer) => {
					if (mine === previewTurn) people = answer.people;
				},
				() => {
					if (mine === previewTurn) people = null;
				}
			);
		}, PREVIEW_MS);
	}

	function change(next: Draft) {
		draft = next;
		problem = null;
		schedulePreview();
	}

	function pick(principal: Principal) {
		change(addEntry(draft, principal));
	}

	function discard() {
		change(saved);
	}

	/** The words of what the server refused. */
	function refusal(error: unknown): string {
		if (error instanceof ApiError) {
			if (error.code === 'calendar_not_owner' || error.code === 'reminders_not_owner')
				return m.share_not_owner();
			if (error.code === 'validation') {
				const fields = error.fields ?? {};
				if (fields.users === 'unknown' || fields.groups === 'unknown')
					return m.share_unknown();
				if (fields.entries === 'too_many') return m.share_max();
				return m.share_invalid();
			}
		}
		return m.share_save_failed();
	}

	/** Sends the draft. True when the server took it. */
	async function save(): Promise<boolean> {
		busy = true;
		problem = null;
		try {
			const answer = await ops.save(toRequest(draft));
			saved = sorted(answer.entries);
			draft = saved;
			if (isAdmin) people = answer.people ?? people;
			toast.success(m.calendar_saved());
			onsaved?.();
			return true;
		} catch (error) {
			problem = refusal(error);
			return false;
		} finally {
			busy = false;
		}
	}

	async function saveAndLeave() {
		if (await save()) {
			leaving = false;
			open = false;
			goOn();
		} else {
			leaving = false;
			destination = null;
		}
	}

	function leaveWithoutSaving() {
		leaving = false;
		draft = saved;
		open = false;
		goOn();
	}

	/**
	 * Every way of closing (the cross, Escape, a click outside) goes through here
	 * when there is a draft: it is not closed, the three-button window asks.
	 */
	function requestClose() {
		if (busy) return;
		if (dirty) leaving = true;
		else open = false;
	}

	function onEscape(event: KeyboardEvent) {
		if (!dirty && !busy) return;
		event.preventDefault();
		if (dirty && !busy) leaving = true;
	}

	function onOutside(event: Event) {
		if (!dirty && !busy) return;
		event.preventDefault();
		if (dirty && !busy && !leaving) leaving = true;
	}

	/** Staying: the focus goes back to the field of people, not to the box behind. */
	function afterGuard(event: Event) {
		if (!open) return;
		event.preventDefault();
		void tick().then(() => search?.focus());
	}

	const label = (e: { kind: 'user' | 'group'; name: string }) =>
		e.kind === 'group' ? m.access_group({ name: e.name }) : e.name;
	const owner = $derived(session.user?.id);
</script>

<Dialog.Root bind:open>
	<Dialog.Content
		onOpenAutoFocus={focusFirstControl}
		onEscapeKeydown={onEscape}
		onInteractOutside={onOutside}
		showCloseButton={false}
		class="flex max-h-[90dvh] flex-col overflow-hidden sm:max-w-lg"
		data-dialog="share-access"
	>
		<button
			type="button"
			data-slot="dialog-close"
			class="absolute end-3 top-3 grid size-8 place-items-center rounded-md text-muted-foreground hover:bg-accent hover:text-foreground pointer-coarse:size-11 [&_svg]:pointer-events-none [&_svg]:size-4"
			onclick={requestClose}
		>
			<XIcon aria-hidden="true" />
			<span class="sr-only">{m.action_close()}</span>
		</button>
		<Dialog.Header>
			<Dialog.Title>{m.share_title({ name })}</Dialog.Title>
			<Dialog.Description>{m.share_help()}</Dialog.Description>
		</Dialog.Header>
		<div
			class="grid min-h-0 flex-1 content-start gap-4 overflow-y-auto"
			data-slot="share-fields"
		>
			{#if phase === 'loading'}
				<p role="status" class="text-sm text-muted-foreground">{m.share_loading()}</p>
			{:else if phase === 'failed'}
				<p role="alert" class="text-sm text-destructive">{m.share_load_failed()}</p>
			{:else}
				<PrincipalSearch
					bind:this={search}
					label={m.access_add_placeholder()}
					disabled={full || busy}
					exclude={(p) =>
						draft.some((e) => keyOf(e) === keyOf(p)) ||
						(p.kind === 'user' && p.id === owner)}
					onpick={pick}
				/>
				{#if full}
					<p class="text-sm text-muted-foreground" data-slot="share-full">
						{m.share_max()}
					</p>
				{/if}
				{#if draft.length === 0}
					<p class="text-sm text-muted-foreground">{m.share_entries_none()}</p>
				{:else}
					<ul
						class="grid gap-1"
						aria-label={m.share_list_label()}
						data-slot="share-entries"
					>
						{#each draft as entry (keyOf(entry))}
							<li
								class="flex flex-wrap items-center gap-2 rounded-md border px-2 py-1.5"
								data-entry={keyOf(entry)}
							>
								<span class="min-w-0 flex-1 truncate text-sm font-medium">
									{label(entry)}
									{#if entry.disabled}
										<span class="font-normal text-muted-foreground">
											· {m.admin_disabled()}
										</span>
									{/if}
									{#if entry.directoryMissing}
										<span class="font-normal text-muted-foreground">
											· {m.share_directory_missing()}
										</span>
									{/if}
								</span>
								<select
									class="h-9 rounded-md border border-input bg-secondary px-2 text-sm outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40 pointer-coarse:h-11"
									aria-label={m.share_level_label({ name: entry.name })}
									value={entry.level}
									disabled={busy}
									onchange={(event) =>
										change(
											setLevel(
												draft,
												entry,
												event.currentTarget.value as ShareLevel
											)
										)}
								>
									<option value="read">{m.access_level_read()}</option>
									<option value="edit">{m.access_level_write()}</option>
								</select>
								<Button
									type="button"
									variant="ghost"
									size="icon"
									disabled={busy}
									aria-label={m.share_remove({ name: entry.name })}
									onclick={() => change(removeEntry(draft, entry))}
								>
									<XIcon aria-hidden="true" />
								</Button>
							</li>
						{/each}
					</ul>
				{/if}
				{#if isAdmin && people !== null}
					<p class="text-sm text-muted-foreground" role="status" data-slot="share-people">
						{people === 0 ? m.share_nobody() : m.share_people({ count: people })}
					</p>
				{/if}
				{#if problem}
					<p role="alert" class="text-sm text-destructive" data-slot="share-problem">
						{problem}
					</p>
				{/if}
			{/if}
		</div>
		{#if dirty}
			<div
				role="region"
				aria-label={m.pending_title()}
				data-slot="share-save-bar"
				class="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-2 border-t pt-3"
			>
				<p class="flex-1 basis-40 text-sm font-semibold" role="status">
					{m.pending_title()}
					<span class="font-normal text-muted-foreground">
						· {m.pending_count({ count: changes })}
					</span>
				</p>
				<div class="flex gap-2">
					<Button variant="secondary" disabled={busy} onclick={discard}>
						{m.action_cancel()}
					</Button>
					<Button loading={busy} onclick={() => void save()}>{m.action_save()}</Button>
				</div>
			</div>
		{/if}
	</Dialog.Content>
</Dialog.Root>

<Dialog.Root
	open={leaving}
	onOpenChange={(next) => {
		leaving = next;
		// "Stay": the held-back navigation is dropped.
		if (!next) destination = null;
	}}
>
	<Dialog.Content
		showCloseButton={false}
		onEscapeKeydown={(event) => busy && event.preventDefault()}
		onInteractOutside={(event) => busy && event.preventDefault()}
		data-dialog="share-leave-guard"
		onCloseAutoFocus={afterGuard}
		onOpenAutoFocus={(event) => {
			event.preventDefault();
			document.getElementById('share-leave-stay')?.focus();
		}}
	>
		<Dialog.Header>
			<Dialog.Title>{m.leave_title()}</Dialog.Title>
			<Dialog.Description>{m.leave_text()}</Dialog.Description>
		</Dialog.Header>
		<Dialog.Footer class="sm:flex-wrap">
			<Dialog.Close
				id="share-leave-stay"
				disabled={busy}
				class={buttonVariants({ variant: 'ghost' })}
			>
				{m.leave_stay()}
			</Dialog.Close>
			<Button variant="secondary" disabled={busy} onclick={leaveWithoutSaving}>
				{m.leave_discard()}
			</Button>
			<Button loading={busy} onclick={saveAndLeave}>{m.leave_save()}</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
