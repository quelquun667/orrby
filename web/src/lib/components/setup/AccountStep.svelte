<script lang="ts">
	import Field from '#lib/components/auth/Field.svelte';
	import * as m from '#lib/paraglide/messages.js';
	import { passwordHint } from '#lib/auth/kinds.ts';
	import { accountRule } from '#lib/auth/rules.ts';
	import type { SetupForm } from '#lib/setup/model.ts';

	/* Step 1: the administrator's username and password. */
	let {
		form,
		errorFor,
		touch,
		edit
	}: {
		form: SetupForm;
		errorFor: (field: string) => string | null;
		touch: (field: string) => void;
		edit: (field: string) => void;
	} = $props();
</script>

<h2 id="step-title" class="text-xl font-bold">{m.setup_account_title()}</h2>
<p class="mt-1 text-muted-foreground">{m.setup_account_intro()}</p>

<div class="mt-5 flex flex-col gap-5">
	<Field
		id="setup-username"
		label={m.field_username()}
		bind:value={form.username}
		error={errorFor('admin.username')}
		hint={m.setup_username_hint()}
		autocomplete="username"
		autocapitalize="none"
		spellcheck={false}
		data-autofocus=""
		onblur={() => touch('admin.username')}
		oninput={() => edit('admin.username')}
	/>
	<Field
		id="setup-password"
		label={m.field_password()}
		bind:value={form.password}
		error={errorFor('admin.password')}
		hint={passwordHint(accountRule())}
		password
		strengthFor={form.username}
		autocomplete="new-password"
		onblur={() => touch('admin.password')}
		oninput={() => edit('admin.password')}
	/>
</div>
