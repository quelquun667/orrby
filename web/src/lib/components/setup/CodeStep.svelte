<script lang="ts">
	import CircleAlertIcon from '@lucide/svelte/icons/circle-alert';
	import TerminalIcon from '@lucide/svelte/icons/terminal';
	import { readShowSudo, shownCommand } from '#lib/admin/updates.ts';
	import SudoToggle from '#lib/components/admin/SudoToggle.svelte';
	import Field from '#lib/components/auth/Field.svelte';
	import * as m from '#lib/paraglide/messages.js';

	/*
	 * Before the steps: the setup code Orrby printed in its logs, and where to
	 * find it. The commands keep only the last line with a code: every request
	 * is logged too, so the code soon scrolls out of a plain `docker logs`, and
	 * a new code follows each restart and each expired code (an hour). `problem` is the server's answer (wrong code, too many tries,
	 * a restart that changed the code); `error` is the field's own check.
	 */
	let {
		code = $bindable(),
		error,
		problem,
		touch,
		edit
	}: {
		code: string;
		error: string | null;
		problem: string | null;
		touch: () => void;
		edit: () => void;
	} = $props();

	/** The "Show sudo" box: the browser's memory, ticked without one. */
	let showSudo = $state(readShowSudo());

	const COMMANDS = [
		{
			label: m.setup_code_where_docker,
			command: 'docker logs orrby 2>&1 | grep setup_code | tail -n 1'
		},
		{
			label: m.setup_code_where_other,
			command: 'sudo journalctl -u orrby | grep setup_code | tail -n 1'
		}
	];
</script>

<h2 id="step-title" class="text-xl font-bold">{m.setup_code_title()}</h2>
<p class="mt-1 text-muted-foreground">{m.setup_code_intro()}</p>

{#if problem}
	<p
		id="setup-code-problem"
		role="alert"
		class="mt-5 flex items-start gap-2 rounded-lg bg-destructive-soft p-3 text-destructive"
	>
		<CircleAlertIcon class="mt-0.5 size-4 shrink-0" aria-hidden="true" />
		<span>{problem}</span>
	</p>
{/if}

<Field
	id="setup-code"
	class="mt-5"
	label={m.setup_code_label()}
	bind:value={code}
	{error}
	hint={m.setup_code_hint()}
	aria-describedby={problem ? 'setup-code-problem' : undefined}
	autocomplete="off"
	autocapitalize="characters"
	spellcheck={false}
	maxlength={32}
	data-autofocus=""
	onblur={touch}
	oninput={edit}
/>

<section aria-labelledby="setup-code-where" class="mt-6 rounded-lg bg-secondary p-4">
	<h3 id="setup-code-where" class="flex items-center gap-2 font-semibold">
		<TerminalIcon class="size-4 text-muted-foreground" aria-hidden="true" />
		{m.setup_code_where_title()}
	</h3>
	<ul class="mt-3 flex flex-col gap-3">
		{#each COMMANDS as { label, command } (command)}
			<li class="flex flex-col gap-1.5 text-sm">
				<span>{label()}</span>
				<code
					class="max-w-full self-start rounded-md border border-border bg-card px-2.5 py-1 font-mono text-sm break-words"
				>
					{shownCommand(command, showSudo)}
				</code>
			</li>
		{/each}
	</ul>
	<div class="mt-3"><SudoToggle bind:show={showSudo} /></div>
	<p class="mt-3 text-sm text-muted-foreground">{m.setup_code_where_line()}</p>
</section>
