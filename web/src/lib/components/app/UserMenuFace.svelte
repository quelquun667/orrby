<script lang="ts" module>
	import { cn } from '#lib/utils.ts';

	/** The classes of the button that opens the user menu (the real one and the stand-in). */
	export function triggerClass(collapsed: boolean, tall: boolean): string {
		return cn(
			'flex w-full cursor-pointer items-center gap-2.5 rounded-md px-1.5 text-start transition-colors duration-(--duration-fast) hover:bg-accent',
			tall ? 'h-12' : 'h-11',
			collapsed && 'justify-center px-0'
		);
	}
</script>

<script lang="ts">
	import ChevronsUpDownIcon from '@lucide/svelte/icons/chevrons-up-down';

	/* What the user menu button shows: the initial, and the name when the sidebar is open. */
	let { name, collapsed }: { name: string; collapsed: boolean } = $props();
</script>

<span
	class="grid size-[30px] shrink-0 place-items-center rounded-full bg-primary text-sm font-bold text-primary-foreground"
	aria-hidden="true"
>
	{name.charAt(0).toUpperCase()}
</span>
{#if !collapsed}
	<span class="flex-1 truncate font-semibold">{name}</span>
	<ChevronsUpDownIcon class="size-[18px] text-muted-foreground" aria-hidden="true" />
{/if}
