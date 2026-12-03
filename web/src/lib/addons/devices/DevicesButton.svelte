<script lang="ts">
	import MonitorSmartphoneIcon from '@lucide/svelte/icons/monitor-smartphone';
	import { Button } from '#lib/components/ui/button/index.ts';
	import { addon_devices_button, addon_devices_button_waiting } from '#lib/paraglide/messages.js';
	import { devices } from './shared.svelte.ts';
	import type { DevicesStore } from './store.svelte.ts';

	/*
	 * The "Devices" button of the top bar: it opens the dialog (kept by
	 * DevicesHost), and says how many files wait for this device.
	 */
	let { phone = false, store = devices }: { phone?: boolean; store?: DevicesStore } = $props();

	const waiting = $derived(store.incoming.length);
	const label = $derived(
		waiting > 0 ? addon_devices_button_waiting({ count: waiting }) : addon_devices_button()
	);
</script>

<Button
	type="button"
	variant={phone ? 'ghost' : 'secondary'}
	size="icon"
	class="relative {phone ? 'size-11' : ''}"
	aria-label={label}
	title={addon_devices_button()}
	aria-haspopup="dialog"
	data-devices-button
	onclick={() => (store.dialogOpen = true)}
>
	<MonitorSmartphoneIcon class={phone ? 'size-[22px]' : 'size-[18px]'} aria-hidden="true" />
	{#if waiting > 0}
		<span
			class="absolute -end-1 -top-1 grid min-w-4.5 place-items-center rounded-full bg-primary px-1 text-[11px] leading-[18px] font-bold text-primary-foreground"
			aria-hidden="true"
		>
			{waiting}
		</span>
	{/if}
</Button>
