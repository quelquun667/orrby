<script lang="ts">
	import { api } from '#lib/api/index.ts';
	import type { StorageMove, StorageMoveProblem } from '#lib/api/types.ts';
	import ConfirmDialog from '#lib/components/app/ConfirmDialog.svelte';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { errorText } from '#lib/storage/move.ts';

	/*
	 * The files that could not be read before the switch (missing from the
	 * source, or different from what Orrby recorded). They stay unreadable
	 * after it; the person decides to switch anyway. The approval carries
	 * the number the person saw: when it changed since, the server answers
	 * `move_problems_changed` and the list is read again.
	 */
	let {
		move,
		busy = false,
		onapprove,
		oncancel
	}: {
		move: StorageMove;
		busy?: boolean;
		/** Receives the number seen. */
		onapprove: (seen: number) => void | Promise<void>;
		oncancel: () => void | Promise<void>;
	} = $props();

	/** The server shows at most this many of them. */
	const SHOWN = 1000;

	let problems = $state<StorageMoveProblem[]>([]);
	let next = $state<string | undefined>(undefined);
	let loading = $state(false);
	let failed = $state<string | null>(null);
	let cancelOpen = $state(false);
	let seen = $state(0);

	const WHAT = {
		file: m.move_problem_file,
		version: m.move_problem_version,
		thumbnail: m.move_problem_thumbnail,
		addon: m.move_problem_addon,
		unknown: m.move_problem_unknown
	};

	async function load(from?: string) {
		loading = true;
		failed = null;
		try {
			const page = await api.storageMoveProblems(from);
			problems = from ? [...problems, ...page.problems] : page.problems;
			next = page.next;
		} catch (error) {
			failed = errorText(error);
		} finally {
			loading = false;
		}
	}

	// The count this list was read for: a new one reads the list again.
	$effect(() => {
		const count = move.problems;
		seen = count;
		void load();
	});

	const more = $derived(Math.max(0, move.problems - problems.length));
</script>

<section
	aria-labelledby="move-problems-title"
	class="flex flex-col gap-3"
	data-testid="move-problems"
>
	<h3 id="move-problems-title" class="text-lg font-semibold">{m.move_title()}</h3>
	<div class="flex flex-col gap-3 rounded-lg border border-border-strong p-4">
		<p role="status" data-testid="move-problems-text">
			{m.move_problems_text({ count: move.problems })}
		</p>
		{#if problems.length > 0}
			<ul aria-label={m.move_problems_list()} class="max-h-64 overflow-auto text-sm">
				{#each problems as problem, index (index)}
					<li class="flex flex-wrap gap-x-2 border-b border-border py-1 last:border-b-0">
						<span class="min-w-0 font-mono break-all">{problem.name}</span>
						<span class="text-muted-foreground">
							{WHAT[problem.what]()},
							{problem.kind === 'source_missing'
								? m.move_problem_missing()
								: m.move_problem_mismatch()}
						</span>
					</li>
				{/each}
			</ul>
			{#if next && problems.length < SHOWN}
				<div>
					<Button variant="ghost" size="sm" disabled={loading} onclick={() => load(next)}>
						{m.move_problems_next()}
					</Button>
				</div>
			{:else if more > 0}
				<p class="text-sm text-muted-foreground">{m.move_problems_more({ count: more })}</p>
			{/if}
		{/if}
		{#if failed}
			<p role="alert" class="text-sm text-destructive">{failed}</p>
		{/if}
		<div class="flex flex-wrap gap-2">
			<Button disabled={busy} onclick={() => onapprove(seen)} data-testid="move-approve">
				{m.move_problems_approve()}
			</Button>
			<Button variant="ghost" disabled={busy} onclick={() => (cancelOpen = true)}>
				{m.move_cancel()}
			</Button>
		</div>
	</div>
</section>

<ConfirmDialog
	bind:open={cancelOpen}
	title={m.move_cancel_title()}
	description={m.move_cancel_text()}
	confirmLabel={m.move_cancel_confirm()}
	cancelLabel={m.move_cancel_keep()}
	onconfirm={oncancel}
/>
