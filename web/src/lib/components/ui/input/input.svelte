<script lang="ts">
	import type { HTMLInputAttributes, HTMLInputTypeAttribute } from 'svelte/elements';
	import { cn, type WithElementRef } from '#lib/utils.ts';

	type InputType = Exclude<HTMLInputTypeAttribute, 'file'>;

	type Props = WithElementRef<
		Omit<HTMLInputAttributes, 'type'> &
			({ type: 'file'; files?: FileList } | { type?: InputType; files?: undefined })
	>;

	let {
		ref = $bindable(null),
		value = $bindable(),
		type,
		files = $bindable(),
		class: className,
		'data-slot': dataSlot = 'input',
		...restProps
	}: Props = $props();

	// A filled field: the 1 px border reaches 3:1 against the page. The 16 px
	// text on touch screens stops iOS from zooming in on focus.
	const base = [
		'flex h-10 w-full min-w-0 rounded-md border border-input bg-secondary px-3 text-base text-foreground outline-none pointer-coarse:h-11 pointer-coarse:text-lg',
		'placeholder:text-muted-foreground',
		'focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40',
		'aria-invalid:border-destructive aria-invalid:focus-visible:ring-destructive/30',
		'disabled:cursor-not-allowed disabled:opacity-50'
	];
</script>

{#if type === 'file'}
	<input
		bind:this={ref}
		data-slot={dataSlot}
		class={cn(
			base,
			'items-center pt-2 pb-0 file:me-3 file:border-0 file:bg-transparent file:text-base file:font-semibold file:text-primary-ink',
			className
		)}
		type="file"
		bind:files
		bind:value
		{...restProps}
	/>
{:else}
	<input
		bind:this={ref}
		data-slot={dataSlot}
		class={cn(base, 'py-1', className)}
		{type}
		bind:value
		{...restProps}
	/>
{/if}
