<script lang="ts">
	import type { HTMLAttributes } from 'svelte/elements';
	import { cn, type WithElementRef } from '#lib/utils.ts';

	let {
		ref = $bindable(null),
		class: className,
		children,
		...restProps
	}: WithElementRef<HTMLAttributes<HTMLDivElement>> = $props();
</script>

<div
	bind:this={ref}
	data-slot="dialog-header"
	class={cn(
		// Room for the close button of the dialog (data-close-button on the content): 44 px wide
		// from the edge, 56 px with a touch screen (size-11), minus the padding of the content.
		'flex flex-col gap-2 text-start group-data-[close-button]/dialog:pe-8 group-data-[close-button]/dialog:pointer-coarse:pe-11',
		className
	)}
	{...restProps}
>
	{@render children?.()}
</div>
