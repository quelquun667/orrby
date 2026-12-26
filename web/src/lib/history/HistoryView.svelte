<script lang="ts">
	import type { Snippet } from 'svelte';
	import { onDestroy, untrack } from 'svelte';
	import { toast } from 'svelte-sonner';
	import { canChange, explorer, files } from '#lib/files/explorer.svelte.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import {
		action_retry,
		action_undo,
		history_back_to_present,
		history_banner,
		history_close,
		history_err_load,
		history_loading,
		history_toast_incomplete,
		history_toast_restored,
		history_toast_undone
	} from '#lib/paraglide/messages.js';
	import { shell } from '#lib/shell/shell.svelte.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { Skeleton } from '#lib/components/ui/skeleton/index.ts';
	import { historyErrorMessage } from './errors.ts';
	import { timeMachine } from './mode.svelte.ts';
	import PastList from './PastList.svelte';
	import { canRestoreRow, liveRows, rowsOf, type PastRow } from './past-rows.ts';
	import RestoreDialog from './RestoreDialog.svelte';
	import type { RestoreOutcome, RestoreTarget } from './restore.ts';
	import { undoRestore } from './restore.ts';
	import TimeBar from './TimeBar.svelte';
	import { badgeDate } from './timeline.ts';
	import { PastView } from './view.svelte.ts';

	/*
	 * The time machine on the folder on screen: the time bar at the bottom and,
	 * while the cursor is in the past, the folder as it was in place of the live
	 * list (`live`). It is its own chunk, loaded by the first click on the clock.
	 */
	let { live }: { live: Snippet } = $props();

	const api = explorer.api;
	const spaceId = explorer.space?.id ?? 0;
	const view = new PastView(api, spaceId);
	/** The folder of the route: where "back to the present" and the restores of the whole folder are. */
	const home = explorer.folder?.id ?? null;
	void view.open(home);
	onDestroy(() => {
		view.dispose();
		timeMachine.at = null;
	});

	// Nothing of the live list is selected while the past shows: no action can reach it.
	$effect(() => {
		if (timeMachine.past) untrack(() => files.select(null));
	});

	const phone = $derived(shell.isPhone);
	const mayRestore = $derived(
		canChange(explorer.access, explorer.space?.kind, explorer.space ?? undefined)
	);

	// The rows: the live ones the moment the cursor leaves the present, so the list fades from one to the other.
	let rows = $state.raw<PastRow[]>([]);
	$effect(() => {
		const children = view.children;
		const atPresent = view.position >= view.stops.length;
		if (children) rows = rowsOf(children);
		else if (atPresent) rows = [];
		else
			untrack(() => {
				if (rows.length === 0) rows = liveRows(files.entries);
			});
	});

	const past = $derived(timeMachine.past);

	// What the dialog restores: the whole folder on screen, or one item of it.
	let dialog = $state.raw<{ target: RestoreTarget; name: string } | null>(null);
	let dialogOpen = $state(false);
	function ask(target: RestoreTarget, name: string) {
		dialog = { target, name };
		dialogOpen = true;
	}
	const folderTarget = $derived<RestoreTarget>(
		view.folderId === null ? { spaceId } : { nodeId: view.folderId }
	);

	async function done(result: RestoreOutcome, at: number) {
		const undoTarget = result.undoTarget;
		timeMachine.close();
		await explorer.reload();
		// Some changes could not be made (an item changed under the restore, or
		// it stopped): running it again puts back what is left.
		const say = result.remaining > 0 ? toast.warning : toast;
		const message =
			result.remaining > 0
				? history_toast_incomplete({ count: result.remaining })
				: history_toast_restored({ date: badgeDate(at, getLocale(), view.nowS) });
		say(message, {
			duration: 12_000,
			...(result.undoAt === null || undoTarget === null
				? {}
				: {
						action: {
							label: action_undo(),
							onClick: () =>
								void undoRestore(api, undoTarget, result.undoAt!)
									.then(() => explorer.reload())
									.then(() => toast(history_toast_undone()))
									.catch((error) => toast.error(historyErrorMessage(error)))
						}
					})
		});
	}

	function openFolder(row: PastRow) {
		void view.enter(row.entry.id);
	}

	const crumbs = $derived.by(() => {
		const children = view.children;
		if (!children) return [];
		return [
			{ id: null as string | null, name: explorer.rootLabel },
			...children.path.map((p) => ({ id: p.id as string | null, name: p.name })),
			...(children.folder
				? [{ id: children.folder.id as string | null, name: children.folder.name }]
				: [])
		];
	});
</script>

{#if past}
	<div class={['flex min-h-0 flex-1 flex-col', { 'pb-72': phone }]}>
		<p
			role="status"
			data-testid="past-banner"
			class="mb-2 flex items-center gap-2 rounded-md bg-primary-soft px-3 py-2 text-sm text-primary-ink md:mx-2.5"
		>
			{history_banner()}
			<Button
				variant="secondary"
				size="sm"
				class="ms-auto"
				onclick={() => void view.present()}
			>
				{history_back_to_present()}
			</Button>
		</p>
		{#if crumbs.length > 1}
			<nav
				class="mb-1 flex flex-wrap items-center gap-1 text-sm text-muted-foreground md:px-2.5"
			>
				{#each crumbs as crumb, index (index)}
					{#if index < crumbs.length - 1}
						<button
							type="button"
							class="rounded cursor-pointer px-1 hover:bg-accent hover:text-foreground"
							onclick={() => void view.enter(crumb.id)}
						>
							{crumb.name}
						</button><span aria-hidden="true">/</span>
					{:else}
						<span class="px-1 font-semibold text-foreground" aria-current="page">
							{crumb.name}
						</span>
					{/if}
				{/each}
			</nav>
		{/if}
		{#if view.error}
			<div role="alert" class="flex flex-col items-center gap-2 px-6 pt-10 text-center">
				<p>{historyErrorMessage(view.error)}</p>
				<Button variant="secondary" onclick={() => void view.go(view.position)}>
					{action_retry()}
				</Button>
			</div>
		{:else if view.children === null && rows.length === 0}
			<div role="status" aria-busy="true" class="px-2.5 pt-2">
				<span class="sr-only">{history_loading()}</span>
				<Skeleton class="h-8 w-1/2" />
			</div>
		{:else}
			<PastList
				{rows}
				at={view.children?.at ?? view.at ?? 0}
				canRestore={mayRestore}
				onopen={openFolder}
				onrestore={(row) =>
					canRestoreRow(row) && ask({ nodeId: row.entry.id }, row.entry.name)}
			/>
		{/if}
	</div>
{:else}
	{@render live()}
{/if}

{#if view.status === 'loading' && !view.loaded}
	<p role="status" class="sr-only">{history_loading()}</p>
{:else if view.status === 'error'}
	<div
		role="alert"
		class="flex items-center gap-3 border-t px-4 py-3"
		data-testid="history-failed"
	>
		<p>
			{view.failure === 'unavailable' ? historyErrorMessage(view.error) : history_err_load()}
		</p>
		<Button variant="secondary" class="ms-auto" onclick={() => void view.open(view.folderId)}>
			{action_retry()}
		</Button>
		<Button variant="ghost" onclick={() => timeMachine.close()}>{history_close()}</Button>
	</div>
{:else if view.loaded}
	<TimeBar
		{view}
		{phone}
		canRestore={mayRestore}
		onrestore={() => ask(folderTarget, view.children?.folder?.name ?? explorer.title)}
		onclose={() => timeMachine.close()}
	/>
{/if}

{#if dialog && view.at !== null}
	<RestoreDialog
		bind:open={dialogOpen}
		{api}
		target={dialog.target}
		at={view.at}
		name={dialog.name}
		nowS={view.nowS}
		ondone={(result) => void done(result, view.at ?? 0)}
	/>
{/if}
