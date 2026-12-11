<script lang="ts">
	import { tick } from 'svelte';
	import * as m from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';

	type Install = 'docker' | 'binary';

	/*
	 * The choice between the Docker steps and the binary steps: a group of two
	 * radio buttons. One stop for Tab (the chosen one), the arrows move and
	 * choose, with a visible focus. The detected installation carries a small
	 * mention.
	 */
	let {
		value = $bindable(),
		detected,
		label
	}: { value: Install; detected: Install; label: string } = $props();

	const OPTIONS: { id: Install; name: () => string }[] = [
		{ id: 'docker', name: () => m.updates_install_docker() },
		{ id: 'binary', name: () => m.updates_install_binary() }
	];

	let buttons: Record<Install, HTMLButtonElement | undefined> = $state({
		docker: undefined,
		binary: undefined
	});

	async function onkeydown(event: KeyboardEvent) {
		let next: Install | null = null;
		switch (event.key) {
			case 'ArrowRight':
			case 'ArrowDown':
				next = value === 'docker' ? 'binary' : 'docker';
				break;
			case 'ArrowLeft':
			case 'ArrowUp':
				next = value === 'binary' ? 'docker' : 'binary';
				break;
			case 'Home':
				next = 'docker';
				break;
			case 'End':
				next = 'binary';
				break;
		}
		if (!next) return;
		event.preventDefault();
		value = next;
		await tick();
		buttons[next]?.focus();
	}
</script>

<div role="radiogroup" aria-label={label} class="flex flex-wrap gap-2" data-install-choice>
	{#each OPTIONS as option (option.id)}
		<button
			type="button"
			role="radio"
			aria-checked={value === option.id}
			tabindex={value === option.id ? 0 : -1}
			data-install={option.id}
			bind:this={buttons[option.id]}
			class={cn(
				'inline-flex h-10 items-center gap-2 rounded-md border border-border-strong bg-card px-4 text-sm font-semibold hover:bg-accent focus-visible:ring-[3px] focus-visible:ring-ring/40 focus-visible:outline-none',
				value === option.id && 'border-primary bg-primary-soft'
			)}
			onclick={() => (value = option.id)}
			{onkeydown}
		>
			{option.name()}
			{#if detected === option.id}
				<span class="text-xs font-normal text-muted-foreground" data-detected>
					{m.updates_detected_mark()}
				</span>
			{/if}
		</button>
	{/each}
</div>
