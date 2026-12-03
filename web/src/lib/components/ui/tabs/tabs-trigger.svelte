<script lang="ts">
	import { Tabs as TabsPrimitive } from 'bits-ui';
	import { cn } from '#lib/utils.ts';

	let {
		ref = $bindable(null),
		class: className,
		...restProps
	}: TabsPrimitive.TriggerProps = $props();
</script>

<!-- The underline grows from the middle (transform) and fades in (opacity). -->
<TabsPrimitive.Trigger
	bind:ref
	data-slot="tabs-trigger"
	class={cn(
		'relative inline-flex h-10 shrink-0 items-center justify-center gap-2 px-3 text-base font-semibold whitespace-nowrap text-muted-foreground pointer-coarse:h-11',
		'hover:text-foreground data-[state=active]:text-primary-ink',
		'disabled:pointer-events-none disabled:opacity-50',
		'after:absolute after:inset-x-2 after:-bottom-px after:h-0.5 after:scale-x-50 after:rounded-full after:bg-primary after:opacity-0 after:transition-[transform,opacity] after:duration-(--duration-base) after:ease-out data-[state=active]:after:scale-x-100 data-[state=active]:after:opacity-100 motion-reduce:after:scale-x-100',
		'[&_svg]:pointer-events-none [&_svg]:size-4 [&_svg]:shrink-0',
		className
	)}
	{...restProps}
/>
