<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import { untrack } from 'svelte';
	import { api, ApiError } from '#lib/api/index.ts';
	import type { AdminStorage, OldStorage, StorageMove } from '#lib/api/types.ts';
	import MoveCard from '#lib/components/storage/move/MoveCard.svelte';
	import MoveProblems from '#lib/components/storage/move/MoveProblems.svelte';
	import MoveProgress from '#lib/components/storage/move/MoveProgress.svelte';
	import MoveResult from '#lib/components/storage/move/MoveResult.svelte';
	import OldStorageCard from '#lib/components/storage/move/OldStorageCard.svelte';
	import * as m from '#lib/paraglide/messages.js';
	import { errorText, isOpen, viewOf } from '#lib/storage/move.ts';
	import { reportMove } from '#lib/storage/move-watch.svelte.ts';

	/*
	 * Everything about moving the storage on Administration > Storage: the
	 * card that starts a move, the copy in progress, the files that could not
	 * be read, the result, and the old storage kept after it. The page gives
	 * the storage it read; this section follows the move on its own (every 2
	 * seconds while one runs and the page is visible) and tells the page when
	 * the move ended, so the page reads the storage again (the backend changed).
	 */
	let {
		storage,
		onchanged
	}: {
		storage: AdminStorage;
		/** A move ended, or the old storage went away: read the storage again. */
		onchanged: () => void;
	} = $props();

	const POLL_MS = 2000;

	// `?? null`: a server that does not send them yet (before 1.10.0) has no move.
	let move = $state<StorageMove | null>(untrack(() => storage.move ?? null));
	let old = $state<OldStorage | null>(untrack(() => storage.old ?? null));
	$effect(() => {
		move = storage.move ?? null;
		old = storage.old ?? null;
	});
	// The band of the pages follows what this page knows (it asks the server again only for a move).
	$effect(() => reportMove(move, old));

	let busy = $state(false);
	let error = $state<string | null>(null);

	const view = $derived(viewOf(move, old));
	const following = $derived(isOpen(move) || move?.state === 'old_deleting');

	function apply(nextMove: StorageMove | null, nextOld: OldStorage | null) {
		const wasFollowing = following;
		move = nextMove;
		old = nextOld;
		if (wasFollowing && !(isOpen(nextMove) || nextMove?.state === 'old_deleting')) onchanged();
	}

	async function poll() {
		try {
			const answer = await api.storageMove();
			apply(answer.move, answer.old);
		} catch {
			// The next turn tries again; the page already says when the server is out of reach.
		}
	}

	$effect(() => {
		if (!following) return;
		const timer = setInterval(() => {
			if (document.visibilityState !== 'hidden') void poll();
		}, POLL_MS);
		return () => clearInterval(timer);
	});

	/** One action: what it answers replaces the move; a refusal is said and, when the state moved, read again. */
	async function act(
		call: () => Promise<{ move?: StorageMove | null; old?: OldStorage | null }>
	) {
		busy = true;
		error = null;
		try {
			const answer = await call();
			if (answer.move !== undefined || answer.old !== undefined) {
				apply(answer.move ?? move, answer.old !== undefined ? answer.old : old);
			}
		} catch (failure) {
			error = errorText(failure, storage);
			if (
				failure instanceof ApiError &&
				(failure.code === 'move_bad_state' || failure.code === 'move_problems_changed')
			) {
				await poll();
			}
		} finally {
			busy = false;
		}
	}

	function started(next: StorageMove) {
		move = next;
		old = null;
		error = null;
	}
</script>

<div class="flex flex-col gap-4" data-testid="move-section">
	{#if error}
		<p role="alert" class="flex items-start gap-1.5 text-sm text-destructive">
			<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
			<span>{error}</span>
		</p>
	{/if}
	{#if view === 'progress' && move}
		<MoveProgress
			{move}
			{busy}
			onpause={() => act(() => api.pauseStorageMove())}
			onresume={() => act(() => api.resumeStorageMove())}
			oncancel={() => act(() => api.cancelStorageMove())}
		/>
	{:else if view === 'problems' && move}
		<MoveProblems
			{move}
			{busy}
			onapprove={(seen) => act(() => api.approveStorageMove(seen))}
			oncancel={() => act(() => api.cancelStorageMove())}
		/>
	{:else if view === 'result' && move}
		<MoveResult
			{move}
			{busy}
			onretry={() => act(() => api.retryStorageMove())}
			oncancel={() => act(() => api.cancelStorageMove())}
		/>
	{:else if view === 'old' && old}
		{#if move?.state === 'switched'}
			<MoveResult {move} {busy} onretry={() => {}} oncancel={() => {}} />
		{/if}
		<OldStorageCard
			{old}
			encryption={storage.encryption?.state}
			{move}
			{busy}
			onerase={() => act(() => api.eraseOldStorage())}
			onforget={() => act(() => api.forgetOldStorage())}
			onremind={() => act(() => api.remindOldStorageLater())}
		/>
	{:else}
		{#if move?.state === 'cancelled'}
			<p role="status" class="text-sm text-muted-foreground">{m.move_cancelled()}</p>
		{/if}
		<MoveCard {storage} onstarted={started} />
	{/if}
</div>
