<script lang="ts">
	import CopyIcon from '@lucide/svelte/icons/copy';
	import { toast } from 'svelte-sonner';
	import { copyText } from '#lib/clipboard.ts';
	import { Button } from '#lib/components/ui/button/index.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * A command to type on the server: the code on the whole width, above its
	 * "Copy" button. It never breaks at a hyphen or inside a word, whatever the
	 * screen: on a narrow one it scrolls sideways.
	 */
	let { command, label }: { command: string; label: string } = $props();

	async function copy() {
		if (await copyText(command)) toast.success(m.admin_address_copied());
		else toast.error(m.admin_address_copy_failed());
	}
</script>

<div class="flex w-full max-w-full min-w-0 flex-col items-start gap-2" data-command-block>
	<code
		class="rounded block w-full max-w-full min-w-0 overflow-x-auto bg-muted px-2 py-1 font-mono text-sm break-normal whitespace-nowrap"
		tabindex="0"
		data-address-command
	>
		{command}
	</code>
	<Button type="button" variant="secondary" size="sm" onclick={copy}>
		<CopyIcon aria-hidden="true" />{label}
	</Button>
</div>
