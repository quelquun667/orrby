<script lang="ts">
	import BriefcaseBusinessIcon from '@lucide/svelte/icons/briefcase-business';
	import HouseIcon from '@lucide/svelte/icons/house';
	import RadioCard from '#lib/components/auth/RadioCard.svelte';
	import * as m from '#lib/paraglide/messages.js';
	import type { SetupForm } from '#lib/setup/model.ts';

	/* Step 2: who the installation is for. It only sets defaults. */
	let { form }: { form: SetupForm } = $props();
</script>

<h2 id="step-title" tabindex="-1" class="text-xl font-bold outline-none">
	{m.setup_audience_title()}
</h2>
<p class="mt-1 text-muted-foreground">{m.setup_audience_intro()}</p>

<div role="radiogroup" aria-labelledby="step-title" class="mt-5 grid gap-3">
	<RadioCard
		name="audience"
		value="personal"
		bind:group={form.audience}
		icon={HouseIcon}
		title={m.setup_audience_personal_title()}
		description={m.setup_audience_personal_text()}
	/>
	<RadioCard
		name="audience"
		value="team"
		bind:group={form.audience}
		icon={BriefcaseBusinessIcon}
		title={m.setup_audience_team_title()}
		description={m.setup_audience_team_text()}
	/>
</div>
<p class="mt-4 text-sm text-muted-foreground">{m.setup_audience_note()}</p>
