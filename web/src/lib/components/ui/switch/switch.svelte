<script lang="ts">
	import { Switch as SwitchPrimitive } from 'bits-ui';
	import { cn, type WithoutChildrenOrChild } from '#lib/utils.ts';

	/*
	 * An on/off switch. The thumb slides with transform only. The invisible
	 * ::after grows the touch target to 44 px without changing the layout.
	 */
	let {
		ref = $bindable(null),
		checked = $bindable(false),
		class: className,
		...restProps
	}: WithoutChildrenOrChild<SwitchPrimitive.RootProps> = $props();
</script>

<SwitchPrimitive.Root
	bind:ref
	bind:checked
	data-slot="switch"
	class={cn(
		'relative inline-flex h-6 w-10 shrink-0 cursor-pointer items-center rounded-full border-2 border-transparent bg-input transition-colors duration-(--duration-fast) outline-none after:absolute after:-inset-2.5 after:content-[""] focus-visible:ring-[3px] focus-visible:ring-ring/40 disabled:cursor-not-allowed disabled:opacity-50 data-[state=checked]:bg-primary motion-reduce:transition-none',
		className
	)}
	{...restProps}
>
	<SwitchPrimitive.Thumb
		class="pointer-events-none block size-5 translate-x-0 rounded-full bg-white shadow-raised transition-transform duration-(--duration-fast) ease-out data-[state=checked]:translate-x-4 motion-reduce:transition-none"
	/>
</SwitchPrimitive.Root>
