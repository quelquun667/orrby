<script lang="ts">
	import ArchiveRestoreIcon from '@lucide/svelte/icons/archive-restore';
	import ServerIcon from '@lucide/svelte/icons/server';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * After the setup code: a new server, or the restore of a backup. Two
	 * large buttons; the first one has the focus, as the first control of the
	 * screen. Nothing is sent here.
	 */
	let { choose }: { choose: (mode: 'new' | 'restore') => void } = $props();

	const card =
		'flex w-full items-start gap-3 rounded-lg border border-border-strong bg-card p-4 text-left transition-colors hover:border-primary hover:bg-accent focus-visible:border-primary focus-visible:ring-[3px] focus-visible:ring-ring/40 focus-visible:outline-none';
</script>

<h2 id="step-title" tabindex="-1" class="text-xl font-bold outline-none">{m.setup_mode_title()}</h2>
<p class="mt-1 text-muted-foreground">{m.setup_mode_intro()}</p>

<div class="mt-5 flex flex-col gap-3" role="group" aria-labelledby="step-title">
	<button
		type="button"
		class={card}
		data-autofocus=""
		onclick={() => choose('new')}
		data-mode="new"
	>
		<ServerIcon class="mt-0.5 size-5 shrink-0 text-primary" aria-hidden="true" />
		<span>
			<span class="block font-semibold">{m.setup_mode_new()}</span>
			<span class="block text-sm text-muted-foreground">{m.setup_mode_new_text()}</span>
		</span>
	</button>
	<button type="button" class={card} onclick={() => choose('restore')} data-mode="restore">
		<ArchiveRestoreIcon class="mt-0.5 size-5 shrink-0 text-primary" aria-hidden="true" />
		<span>
			<span class="block font-semibold">{m.setup_mode_restore()}</span>
			<span class="block text-sm text-muted-foreground">{m.setup_mode_restore_text()}</span>
		</span>
	</button>
</div>
