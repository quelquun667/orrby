<script lang="ts">
	import { Progress as ProgressPrimitive } from 'bits-ui';
	import { cn, type WithoutChildrenOrChild } from '#lib/utils.ts';

	let {
		ref = $bindable(null),
		class: className,
		max = 100,
		value,
		...restProps
	}: WithoutChildrenOrChild<ProgressPrimitive.RootProps> = $props();

	const indeterminate = $derived(value === null || value === undefined);
	const percent = $derived(Math.min(100, Math.max(0, ((value ?? 0) / (max || 1)) * 100)));
</script>

<ProgressPrimitive.Root
	bind:ref
	data-slot="progress"
	class={cn('relative h-2 w-full overflow-hidden rounded-full bg-muted', className)}
	{value}
	{max}
	{...restProps}
>
	<!-- The fill slides with transform only; it never changes width. -->
	<div
		data-slot="progress-indicator"
		class={[
			'h-full w-full rounded-full bg-primary',
			indeterminate
				? 'ui-progress-indeterminate'
				: 'transition-transform duration-(--duration-slow) ease-out motion-reduce:transition-none'
		]}
		style:transform={indeterminate ? undefined : `translateX(-${100 - percent}%)`}
	></div>
</ProgressPrimitive.Root>
