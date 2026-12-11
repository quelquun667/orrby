<script lang="ts">
	import { tick } from 'svelte';
	import * as m from '#lib/paraglide/messages.js';
	import { cn } from '#lib/utils.ts';

	type Install = 'docker' | 'podman' | 'binary';

	/*
	 * The choice between the Docker steps and the binary steps: a group of three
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
		{ id: 'podman', name: () => m.updates_install_podman() },
		{ id: 'binary', name: () => m.updates_install_binary() }
	];

	let buttons: Record<Install, HTMLButtonElement | undefined> = $state({
		docker: undefined,
		podman: undefined,
		binary: undefined
	});

	async function onkeydown(event: KeyboardEvent) {
		const ids = OPTIONS.map((o) => o.id);
		const at = ids.indexOf(value);
		let next: Install | null = null;
		switch (event.key) {
			case 'ArrowRight':
			case 'ArrowDown':
				next = ids[(at + 1) % ids.length];
				break;
			case 'ArrowLeft':
			case 'ArrowUp':
				next = ids[(at + ids.length - 1) % ids.length];
				break;
			case 'Home':
				next = ids[0];
				break;
			case 'End':
				next = ids[ids.length - 1];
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
