<script lang="ts">
	import { api } from '#lib/api/index.ts';
	import type { FilesCryptProblem } from '#lib/api/types.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { errorText, problemKindText, problemName } from '#lib/storage/crypt.ts';

	/*
	 * The objects the pass could not handle, 100 at a time (the model is the
	 * list of the storage move). Read again when the count the server gave
	 * changes. At most `SHOWN` are listed; the rest is counted.
	 */
	let { count }: { count: number } = $props();

	const SHOWN = 1000;
	let problems = $state<FilesCryptProblem[]>([]);
	let next = $state('');
	let loading = $state(false);
	let failed = $state<string | null>(null);

	async function load(from?: string) {
		loading = true;
		failed = null;
		try {
			const page = await api.filesCryptProblems(from);
			problems = from ? [...problems, ...page.problems] : page.problems;
			next = page.next;
		} catch (error) {
			failed = errorText(error);
		} finally {
			loading = false;
		}
	}

	$effect(() => {
		void count;
		void load();
	});

	const more = $derived(Math.max(0, count - problems.length));
</script>

<div data-testid="crypt-problems">
	{#if problems.length > 0}
		<ul aria-label={m.crypt_problems_list()} class="max-h-64 overflow-auto text-sm">
			{#each problems as problem, index (index)}
				<li class="flex flex-wrap gap-x-2 border-b border-border py-1 last:border-b-0">
					<span class="min-w-0 font-mono break-all">{problemName(problem)}</span>
					<span class="text-muted-foreground">{problemKindText(problem.kind)}</span>
				</li>
			{/each}
		</ul>
		{#if next !== '' && problems.length < SHOWN}
			<div class="mt-1">
				<Button variant="ghost" size="sm" disabled={loading} onclick={() => load(next)}>
					{m.crypt_problems_next()}
				</Button>
			</div>
		{:else if more > 0}
			<p class="text-sm text-muted-foreground">{m.crypt_problems_more({ count: more })}</p>
		{/if}
	{/if}
	{#if failed}
		<p role="alert" class="text-sm text-destructive">{failed}</p>
	{/if}
</div>
