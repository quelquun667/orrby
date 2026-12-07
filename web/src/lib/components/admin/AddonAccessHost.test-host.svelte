<script lang="ts">
	import { noAccess, setAccess, type PendingAccess } from '#lib/addons/model.ts';
	import type { AdminAddon } from '#lib/api/types.ts';
	import AddonAccessBlock from './AddonAccessBlock.svelte';

	// What the page does for the block: it holds the draft, drops it when it equals what is stored, and keeps what was edited.
	let {
		addon,
		onpending,
		onreload
	}: { addon: AdminAddon; onpending?: (pending: PendingAccess) => void; onreload?: () => void } =
		$props();
	let pending = $state.raw<PendingAccess>(noAccess);
	let kept = $state.raw<PendingAccess>(noAccess);
</script>

<AddonAccessBlock
	{addon}
	draft={pending[addon.id] ?? null}
	kept={kept[addon.id] ?? null}
	{onreload}
	onchange={(draft) => {
		kept = { ...kept, [addon.id]: draft };
		pending = setAccess(pending, addon, draft);
		onpending?.(pending);
	}}
/>
