<script lang="ts" generics="T extends string">
	import type { Component } from 'svelte';
	import { cn } from '#lib/utils.ts';

	/*
	 * A large selectable card that is a real radio button: the native input
	 * (hidden, not removed) gives the radiogroup keyboard behaviour (arrows
	 * move and select, Tab leaves the group). The card shows the state.
	 */
	let {
		name,
		value,
		group = $bindable(),
		icon: Icon,
		title,
		description,
		badge,
		disabled = false,
		onchange,
		class: className
	}: {
		name: string;
		value: T;
		group?: T;
		icon: Component<{ class?: string; 'aria-hidden'?: 'true' }>;
		title: string;
		description: string;
		badge?: string;
		/** Shown but not selectable, for a choice that is not available yet. */
		disabled?: boolean;
		onchange?: () => void;
		class?: string;
	} = $props();
</script>

<label
	class={cn(
		'group relative flex cursor-pointer items-start gap-3 rounded-lg border border-border-strong bg-card p-4 transition-colors duration-(--duration-fast) hover:bg-accent has-[input:checked]:border-primary has-[input:checked]:bg-primary-soft has-[input:disabled]:cursor-not-allowed has-[input:disabled]:bg-secondary has-[input:disabled]:opacity-70 has-[input:disabled]:hover:bg-secondary has-[input:focus-visible]:ring-[3px] has-[input:focus-visible]:ring-ring/40',
		className
	)}
>
	<input
		type="radio"
		class="sr-only"
		{name}
		{value}
		bind:group
		{disabled}
		{onchange}
		data-autofocus={group === value ? '' : undefined}
	/>
	<span
		class="grid size-10 shrink-0 place-items-center rounded-md bg-secondary text-primary-ink group-has-[input:checked]:bg-card"
	>
		<Icon class="size-5" aria-hidden="true" />
	</span>
	<span class="flex min-w-0 flex-1 flex-col gap-0.5">
		<span class="flex flex-wrap items-center gap-2">
			<span class="text-lg font-semibold">{title}</span>
			{#if badge}
				<span
					class="rounded-full border border-primary/40 bg-card px-2 py-px text-xs font-semibold text-primary-ink"
				>
					{badge}
				</span>
			{/if}
		</span>
		<span class="text-sm text-muted-foreground group-has-[input:checked]:text-foreground">
			{description}
		</span>
	</span>
	<span
		class="mt-0.5 grid size-5 shrink-0 place-items-center rounded-full border-2 border-input group-has-[input:checked]:border-primary"
		aria-hidden="true"
	>
		<span
			class="size-2.5 scale-0 rounded-full bg-primary transition-transform duration-(--duration-fast) ease-out group-has-[input:checked]:scale-100 motion-reduce:transition-none"
		></span>
	</span>
</label>
