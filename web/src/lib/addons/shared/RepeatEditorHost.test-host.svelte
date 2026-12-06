<script lang="ts">
	import RepeatEditor from './RepeatEditor.svelte';
	import type { RepeatRule } from './repeat.ts';

	/* The editor with a start date field and what it holds, as a form has it. */
	let {
		rule,
		start,
		foreign = null,
		disabled = false,
		seen
	}: {
		rule?: RepeatRule | null;
		start: string;
		foreign?: string | null;
		disabled?: boolean;
		seen: { rule: RepeatRule | null; replaceRule: boolean };
	} = $props();

	let current = $state<RepeatRule | null>(null);
	let replaceRule = $state(false);
	let day = $state('');
	$effect.pre(() => {
		current = rule ?? null;
		day = start;
	});
	$effect(() => {
		seen.rule = current;
		seen.replaceRule = replaceRule;
	});
</script>

<input id="t-start" type="date" bind:value={day} />
<RepeatEditor bind:rule={current} bind:replaceRule start={day} {foreign} {disabled} idPrefix="t" />
