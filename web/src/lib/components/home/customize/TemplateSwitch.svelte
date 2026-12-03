<script lang="ts">
	import type { HomeTemplate } from '#lib/api/types.ts';
	import type { LayoutDraft } from '#lib/home/customize.svelte.ts';
	import * as m from '#lib/paraglide/messages.js';
	import { applyTemplate } from './actions.ts';

	/* "Personal / Team": a template replaces every block (pressed: the one the layout started from). */
	let { draft, wide = false }: { draft: LayoutDraft; wide?: boolean } = $props();

	const TEMPLATES: { id: HomeTemplate; label: () => string }[] = [
		{ id: 'personal', label: m.home_template_personal },
		{ id: 'team', label: m.home_template_team }
	];
</script>

<div
	role="group"
	aria-label={m.home_customize_template()}
	class={['inline-flex gap-0.5 rounded-lg bg-muted p-[3px]', wide && 'flex w-full']}
>
	{#each TEMPLATES as t (t.id)}
		<button
			type="button"
			aria-pressed={draft.layout.template === t.id}
			onclick={() => applyTemplate(draft, t.id)}
			class={[
				'rounded-md px-3.5 font-semibold text-muted-foreground transition-colors duration-(--duration-fast) outline-none hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/40 aria-pressed:bg-card aria-pressed:text-foreground aria-pressed:shadow-raised motion-reduce:transition-none',
				wide ? 'h-11 flex-1' : 'h-[34px]'
			]}
		>
			{t.label()}
		</button>
	{/each}
</div>
