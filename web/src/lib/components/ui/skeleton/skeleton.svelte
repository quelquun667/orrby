<script lang="ts">
	import { cn, type WithElementRef, type WithoutChildren } from '#lib/utils.ts';
	import type { HTMLAttributes } from 'svelte/elements';

	let {
		ref = $bindable(null),
		class: className,
		...restProps
	}: WithoutChildren<WithElementRef<HTMLAttributes<HTMLDivElement>>> = $props();
</script>

<div
	bind:this={ref}
	data-slot="skeleton"
	class={cn('ui-skeleton rounded-md bg-muted', className)}
	{...restProps}
></div>
