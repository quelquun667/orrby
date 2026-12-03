<script lang="ts">
	import { Button, buttonVariants } from '#lib/components/ui/button/index.ts';
	import * as Dialog from '#lib/components/ui/dialog/index.ts';
	import { getLocale } from '#lib/i18n/locale.ts';
	import {
		action_cancel,
		action_restore,
		history_plan_broughtback,
		history_plan_changed,
		history_plan_checking,
		history_plan_moved,
		history_plan_nothing,
		history_plan_restored,
		history_plan_skipped,
		history_plan_trashed,
		history_restore_text,
		history_restore_title,
		history_restoring,
		history_skip_content_gone,
		history_skip_file_type_blocked,
		history_skip_no_access
	} from '#lib/paraglide/messages.js';
	import { failureOf, type RestorePlan } from './contract.ts';
	import { historyErrorMessage } from './errors.ts';
	import {
		applyRestore,
		changesAnything,
		isEmptyPlan,
		planLines,
		rehearse,
		type RestoreOutcome
	} from './restore.ts';
	import type { RestoreApi, RestoreTarget } from './restore.ts';
	import { badgeDate } from './timeline.ts';

	/*
	 * "Restore to this date": first the rehearsal (nothing changes), then a
	 * confirmation that gives the counts, then the real thing. Focus starts on
	 * Cancel, so a stray Enter confirms nothing; it goes back to the button that
	 * opened the dialog.
	 */
	let {
		open = $bindable(false),
		api,
		target,
		at,
		name,
		nowS,
		ondone
	}: {
		open?: boolean;
		api: RestoreApi;
		target: RestoreTarget;
		at: number;
		/** What is restored, as the confirmation names it. */
		name: string;
		nowS: number;
		/** Called once it is applied, with what undoes it (null: it cannot be undone from here) and what is left. */
		ondone: (result: RestoreOutcome) => void;
	} = $props();

	let plan = $state<RestorePlan | null>(null);
	let failure = $state<string | null>(null);
	/** Said above a new plan: the folder changed after the first one was shown. */
	let notice = $state<string | null>(null);
	let working = $state(false);
	let cancelButton = $state<HTMLButtonElement | null>(null);

	// The rehearsal runs each time the dialog opens, on the date and target it was opened with.
	let turn = 0;
	function check() {
		const mine = ++turn;
		plan = null;
		failure = null;
		return rehearse(api, target, at).then(
			(answer) => {
				if (mine === turn) plan = answer;
			},
			(error) => {
				if (mine === turn) failure = historyErrorMessage(error);
			}
		);
	}
	$effect(() => {
		if (!open) return;
		notice = null;
		void check();
		return () => {
			turn++;
		};
	});

	function focusCancel(event: Event) {
		event.preventDefault();
		cancelButton?.focus();
	}

	const line = {
		restored: history_plan_restored,
		changed: history_plan_changed,
		moved: history_plan_moved,
		broughtBack: history_plan_broughtback,
		trashed: history_plan_trashed,
		skipped: history_plan_skipped
	} as const;

	async function confirm() {
		if (plan === null) return;
		working = true;
		failure = null;
		try {
			const result = await applyRestore(api, target, at, plan);
			open = false;
			ondone(result);
		} catch (error) {
			if (failureOf(error).kind === 'plan_changed') {
				// Nothing changed: say so, and work out the plan again for a new answer.
				notice = historyErrorMessage(error);
				await check();
			} else failure = historyErrorMessage(error);
		} finally {
			working = false;
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content onOpenAutoFocus={focusCancel}>
		<Dialog.Header>
			<Dialog.Title>
				{history_restore_title({ date: badgeDate(at, getLocale(), nowS) })}
			</Dialog.Title>
			<Dialog.Description>{history_restore_text({ name })}</Dialog.Description>
		</Dialog.Header>
		<div aria-live="polite" data-testid="restore-plan">
			{#if notice && !failure}
				<p
					role="status"
					class="mb-2 text-sm text-muted-foreground"
					data-testid="plan-changed"
				>
					{notice}
				</p>
			{/if}
			{#if failure}
				<p role="alert" class="text-destructive">{failure}</p>
			{:else if plan === null}
				<p class="text-muted-foreground">{history_plan_checking()}</p>
			{:else if isEmptyPlan(plan)}
				<p>{history_plan_nothing()}</p>
			{:else}
				<ul class="flex flex-col gap-1">
					{#each planLines(plan) as { key, count } (key)}
						<li class="tabular-nums">{line[key]({ count })}</li>
					{/each}
				</ul>
				{#if plan.skipped.length > 0}
					<ul
						class="mt-2 flex max-h-28 flex-col gap-0.5 overflow-y-auto text-sm text-muted-foreground"
					>
						{#each plan.skipped as item (item.id)}
							<li class="truncate">
								{item.name} ({item.reason === 'content_gone'
									? history_skip_content_gone()
									: item.reason === 'file_type_blocked'
										? history_skip_file_type_blocked()
										: history_skip_no_access()})
							</li>
						{/each}
					</ul>
				{/if}
			{/if}
		</div>
		<Dialog.Footer>
			<Dialog.Close class={buttonVariants({ variant: 'ghost' })} bind:ref={cancelButton}>
				{action_cancel()}
			</Dialog.Close>
			<Button disabled={working || plan === null || !changesAnything(plan)} onclick={confirm}>
				{working ? history_restoring() : action_restore()}
			</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
