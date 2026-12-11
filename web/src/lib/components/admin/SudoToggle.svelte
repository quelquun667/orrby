<script lang="ts">
	import { keepShowSudo } from '#lib/admin/updates.ts';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * The "Show sudo in the commands" box under the commands to copy: unticked,
	 * the commands shown and copied have no `sudo` (a root shell has none). The
	 * parent reads the kept value (`readShowSudo`) to start; this keeps each
	 * change in the browser, for the update steps and the setup code step.
	 */
	let { show = $bindable(true) }: { show?: boolean } = $props();
</script>

<label class="flex w-fit items-center gap-2 text-sm font-medium" data-sudo-toggle>
	<input
		type="checkbox"
		class="size-4 accent-primary"
		bind:checked={show}
		onchange={() => keepShowSudo(show)}
	/>
	{m.commands_sudo_show()}
</label>
