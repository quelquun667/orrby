<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import CopyIcon from '@lucide/svelte/icons/copy';
	import InfoIcon from '@lucide/svelte/icons/info';
	import { toast } from 'svelte-sonner';
	import { copyText } from '#lib/clipboard.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { TOOLS_IMAGE_COMMAND, TOOLS_STOP_COMMAND } from '#lib/addons/model.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Administration > Components, when the Tools container still answers and
	 * no added component needs it: it says so, with the command that stops and
	 * removes only that container and the one that deletes its image, each with
	 * a copy button like the command that starts it. Orrby never stops a
	 * container itself (owner's decision, 2026-12-03).
	 */
	const commands = [
		{
			id: 'stop',
			text: m.addons_tools_unneeded_text,
			command: TOOLS_STOP_COMMAND,
			label: m.addons_tools_unneeded_copy_stop
		},
		{
			id: 'image',
			text: m.addons_tools_unneeded_image_text,
			command: TOOLS_IMAGE_COMMAND,
			label: m.addons_tools_unneeded_copy_image
		}
	];

	let copied = $state<string | null>(null);
	let copiedTimer: ReturnType<typeof setTimeout> | undefined;
	async function copy(id: string, command: string) {
		if (await copyText(command)) {
			copied = id;
			toast.success(m.addons_tools_copied());
			// One timer for the one tick shown: a second copy restarts it.
			clearTimeout(copiedTimer);
			copiedTimer = setTimeout(() => {
				copied = null;
			}, 2000);
		} else {
			toast.error(m.addons_tools_copy_failed());
		}
	}
</script>

<div
	data-tools-unneeded
	role="status"
	class="mt-4 flex flex-col gap-3 rounded-lg border border-border bg-secondary p-4 text-sm"
>
	<p class="flex items-center gap-2 text-base font-semibold">
		<InfoIcon class="size-4 shrink-0" aria-hidden="true" />
		{m.addons_tools_unneeded_title()}
	</p>
	{#each commands as step (step.id)}
		<p>{step.text()}</p>
		<div class="flex flex-wrap items-center gap-2" data-command={step.id}>
			<code class="rounded min-w-0 bg-card px-2 py-1.5 font-mono text-[0.8125rem] break-all">
				{step.command}
			</code>
			<Button
				variant="secondary"
				size="sm"
				aria-label={step.label()}
				onclick={() => copy(step.id, step.command)}
			>
				{#if copied === step.id}
					<CheckIcon aria-hidden="true" />
				{:else}
					<CopyIcon aria-hidden="true" />
				{/if}
				{m.addons_tools_copy()}
			</Button>
		</div>
	{/each}
</div>
