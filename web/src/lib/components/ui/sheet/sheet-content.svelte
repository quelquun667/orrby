<script lang="ts">
	import { Dialog as DialogPrimitive } from 'bits-ui';
	import type { ComponentProps, Snippet } from 'svelte';
	import { cn, type WithoutChildrenOrChild } from '#lib/utils.ts';
	import DialogOverlay from '../dialog/dialog-overlay.svelte';
	import DialogPortal from '../dialog/dialog-portal.svelte';

	/*
	 * A panel that slides in from an edge: the bottom sheet of the details and
	 * the drawer of the menu on phones. A Dialog underneath, so it traps focus,
	 * closes on Escape and on a tap on the backdrop.
	 */
	let {
		ref = $bindable(null),
		class: className,
		side = 'bottom',
		portalProps,
		children,
		...restProps
	}: WithoutChildrenOrChild<DialogPrimitive.ContentProps> & {
		side?: 'bottom' | 'left';
		portalProps?: WithoutChildrenOrChild<ComponentProps<typeof DialogPortal>>;
		children: Snippet;
	} = $props();
</script>

<DialogPortal {...portalProps}>
	<DialogOverlay class="z-50" />
	<DialogPrimitive.Content
		bind:ref
		data-slot="sheet-content"
		data-side={side}
		class={cn(
			'ui-sheet fixed z-50 flex flex-col bg-popover text-popover-foreground shadow-overlay outline-none',
			side === 'bottom' && 'inset-x-0 bottom-0 max-h-[92dvh] overflow-y-auto rounded-t-xl',
			side === 'left' && 'inset-y-0 left-0 w-[296px] max-w-[88vw] overflow-y-auto',
			className
		)}
		{...restProps}
	>
		{@render children()}
	</DialogPrimitive.Content>
</DialogPortal>
